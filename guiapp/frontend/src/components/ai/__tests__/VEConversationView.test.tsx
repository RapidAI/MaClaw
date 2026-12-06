import { createRef } from "react";
import { act, render, screen, fireEvent } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
    VEConversationView,
    veLiveActivityLabel,
    formatError,
    classifyAttachmentType,
    formatFileSize,
    fileNameFromPath,
    isBinaryDocumentAttachment,
    isImageAttachment,
    normalizeVEMessageAttachments,
    createSessionWithTimeout,
    classifySessionInitError,
    classifySendError,
    visibleVEStreamContent,
    sanitizeVisibleVEText,
} from "../VEConversationView";
import type { VEConversationViewProps, VEConversationError, VEConversationHandle } from "../VEConversationView";
import type { Theme } from "../aiAssistantPanelTheme";
import { CHAT_BUBBLE_SIDE_TAIL_INSET, CHAT_BUBBLE_SIDE_TAIL_TOP } from "../ChatBubbleFrame";
import { STREAM_COALESCE_FLUSH_MS } from "../streamCoalescer";
import { GroupDiscussionAttachmentPreviewDataURL, GroupDiscussionDownloadAttachment, GroupDiscussionGetConsultationDetail, ListVirtualEmployees, OpenFileOrShowInFolder, SelectAIAssistantFiles } from "../../../../wailsjs/go/main/App";

/**
 * Fold a coalescer burst into state. Since the 33ms stream coalescer landed
 * (build 12451), the first ve:stream_chunk of a burst paints immediately and
 * later chunks flush on its timer — advance just past it instead of running
 * every pending timer.
 */
async function flushStreamBurst() {
    await act(async () => {
        await vi.advanceTimersByTimeAsync(STREAM_COALESCE_FLUSH_MS + 1);
    });
}

// Mock Wails runtime
const eventHandlers = new Map<string, (...args: any[]) => void>();
vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: vi.fn((eventName: string, handler: (...args: any[]) => void) => {
        eventHandlers.set(eventName, handler);
        return () => eventHandlers.delete(eventName);
    }),
    EventsOff: vi.fn((eventName: string) => eventHandlers.delete(eventName)),
}));

vi.mock("../../../../wailsjs/go/main/App", () => ({
    SelectAIAssistantFiles: vi.fn(async () => []),
    GroupDiscussionDownloadAttachment: vi.fn(async () => ({ local_path: "C:\\tmp\\report.pdf" })),
    GroupDiscussionAttachmentPreviewDataURL: vi.fn(async () => "data:image/png;base64,abc123"),
    GroupDiscussionGetConsultationDetail: vi.fn(async () => null),
    ListVirtualEmployees: vi.fn(async () => []),
    OpenFileOrShowInFolder: vi.fn(async () => undefined),
}));

const avatar = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLwNwAAAABJRU5ErkJggg==";

const mockTheme: Theme = {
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
};

function renderConversation(overrides: Partial<VEConversationViewProps> = {}) {
    const initiate = vi.fn().mockResolvedValue({
        session_id: "test-session-1",
        ve_id: "ve-1",
        ve_name: "Test VE",
    });
    const send = vi.fn().mockResolvedValue(undefined);
    const sendWithAttachments = vi.fn().mockResolvedValue(undefined);
    const close = vi.fn().mockResolvedValue(undefined);

    const result = render(
        <VEConversationView
            veId="ve-1"
            veName="Test VE"
            theme={mockTheme}
            lang="zh"
            initiateConversation={initiate}
            sendMessage={send}
            sendMessageWithAttachments={sendWithAttachments}
            closeSession={close}
            {...overrides}
        />
    );

    return { ...result, initiate, send, sendWithAttachments, close };
}

describe("VEConversationView", () => {
    beforeEach(() => {
        eventHandlers.clear();
        vi.useFakeTimers();
    });

    afterEach(() => {
        (SelectAIAssistantFiles as any).mockReset();
        (SelectAIAssistantFiles as any).mockImplementation(async () => []);
        (GroupDiscussionDownloadAttachment as any).mockReset();
        (GroupDiscussionDownloadAttachment as any).mockImplementation(async () => ({ local_path: "C:\\tmp\\report.pdf" }));
        (GroupDiscussionAttachmentPreviewDataURL as any).mockReset();
        (GroupDiscussionAttachmentPreviewDataURL as any).mockImplementation(async () => "data:image/png;base64,abc123");
        (GroupDiscussionGetConsultationDetail as any).mockReset();
        (GroupDiscussionGetConsultationDetail as any).mockImplementation(async () => null);
        (ListVirtualEmployees as any).mockReset();
        (ListVirtualEmployees as any).mockImplementation(async () => []);
        (OpenFileOrShowInFolder as any).mockReset();
        (OpenFileOrShowInFolder as any).mockImplementation(async () => undefined);
        vi.useRealTimers();
    });

    it("drops private reasoning markers from streamed VE content", () => {
        expect(visibleVEStreamContent("\x01private reasoning")).toBe("");
        expect(visibleVEStreamContent("visible\u0000 text\nnext")).toBe("visible text\nnext");
        expect(visibleVEStreamContent("I am \uEB90Kate")).toBe("I am Kate");
        expect(sanitizeVisibleVEText("\x01visible answer")).toBe("visible answer");
    });

    it("does not show the generic coding-agent permission selector", () => {
        renderConversation();

        expect(screen.queryByTestId("ai-permission-mode")).toBeNull();
    });

    it("uses a friendly direct VE name when the tab title is a raw id", () => {
        renderConversation({
            existingSessionId: "test-session-1",
            lang: "en",
            veId: "m_b1821505498d817c",
            veName: "m_b1821505498d817c",
            initialMessages: [{
                id: "raw-ve-name-msg",
                role: "assistant",
                content: "hello",
                timestamp: 1,
            }],
        });

        const list = screen.getByTestId("ve-message-list");
        expect(list.textContent).toContain("Digital employee");
        expect(list.textContent).not.toContain("m_b1821505498d817c");
        expect(screen.getByTestId("ve-input-textarea").getAttribute("placeholder")).toBe("Message Digital employee...");
    });

    it("loads a restored digital employee avatar for message labels", async () => {
        (ListVirtualEmployees as any).mockResolvedValue([{
            id: "profile-1",
            machine_id: "ve-1",
            avatar_data_url: avatar,
        }]);
        renderConversation({
            existingSessionId: "test-session-1",
            initialMessages: [{ id: "avatar-message", role: "assistant", content: "hello", timestamp: 1 }],
        });

        await act(async () => {
            await Promise.resolve();
            await Promise.resolve();
        });
        const avatarImage = screen.getByTestId("ve-msg-avatar-avatar-message");
        expect(avatarImage.getAttribute("src")).toBe(avatar);
    });

    it("does not attribute a group participant's message to the primary employee", () => {
        renderConversation({
            veId: "ve-a",
            avatarDataURL: avatar,
            participants: [
                { id: "ve-a", name: "Agent A", online: true },
                { id: "ve-b", name: "Agent B", online: true },
            ],
            initialMessages: [{
                id: "agent-b-message",
                role: "assistant",
                fromId: "ve-b",
                fromName: "Agent B",
                content: "Reply from B",
                timestamp: 1,
            }],
        });

        expect(screen.queryByTestId("ve-msg-avatar-agent-b-message")).toBeNull();
        expect(screen.getByTestId("ve-msg-label-agent-b-message").textContent).toContain("Agent B");
    });

    it("uses the same wrapping rules for direct digital employee replies", () => {
        renderConversation({
            existingSessionId: "test-session-1",
            initialMessages: [{
                id: "wrap-1",
                role: "assistant",
                content: "一段很长的数字员工回复WithoutSpacesWithoutSpacesWithoutSpacesWithoutSpaces\n第二行",
                timestamp: 1,
            }],
        });

        const bubble = screen.getByTestId("ve-msg-content-wrap-1") as HTMLElement;
        expect(bubble.style.overflowWrap).toBe("anywhere");
        expect(bubble.style.whiteSpace).toBe("pre-wrap");
        expect(screen.getByText("第二行")).toBeTruthy();
        // Corner tail on the name-side top corner (same as AI assistant).
        const tail = screen.getByTestId("ve-msg-content-wrap-1-tail");
        expect(tail.getAttribute("data-side")).toBe("left");
        expect(tail.style.top).toBe(`${CHAT_BUBBLE_SIDE_TAIL_TOP}px`);
        expect(tail.style.left).toBe(`${CHAT_BUBBLE_SIDE_TAIL_INSET}px`);
    });

    it("renders compact markdown headings in digital employee replies as separate lines", () => {
        renderConversation({
            existingSessionId: "test-session-1",
            initialMessages: [{
                id: "weather-1",
                role: "assistant",
                content: "北京天气：####\u{1f4c5}今天\n晴天 0%####\u{1f4c5}明天\n多云",
                timestamp: 1,
            }],
        });

        expect(screen.getByText("北京天气：")).toBeTruthy();
        // Dense capability pictographs are rewritten to plain list markers.
        expect(screen.getByText("今天")).toBeTruthy();
        expect(screen.getByText("晴天 0%")).toBeTruthy();
        expect(screen.getByText("明天")).toBeTruthy();
        expect(screen.getByText("多云")).toBeTruthy();
    });

    it("keeps digital employee table narrative outside the grid", () => {
        renderConversation({
            existingSessionId: "test-session-1",
            initialMessages: [{
                id: "table-1",
                role: "assistant",
                content: "| \u597d\u7684\uff0c\u6211\u6765\u770b\u770b\u4f60\u7684\u76ee\u5f55\u91cc\u6709\u6ca1\u6709\u6559\u5b66\u697c\u7684\u56fe\u7247 | \u6587\u4ef6\u540d | \u5927\u5c0f |\n| --- | --- | --- |\n| \u7b2c1\u6559\u5b66\u697c.jpg | 57KB | |\n| \u7b2c2\u6559\u5b66\u697c3.jpg | 49KB | \u4f60\u60f3\u8981\u54ea\u4e00\u5f20\uff1f |",
                timestamp: 1,
            }],
        });

        expect(screen.getByTestId("markdown-table-prefix").textContent).toContain("\u6211\u6765\u770b\u770b");
        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("thead th")).toHaveLength(2);
        expect(table.querySelector("thead")?.textContent).toContain("\u6587\u4ef6\u540d");
        expect(table.querySelector("thead")?.textContent).toContain("\u5927\u5c0f");
        expect(table.querySelector("thead")?.textContent).not.toContain("\u6211\u6765\u770b\u770b");
        expect(screen.getByTestId("markdown-table-note").textContent).toContain("\u4f60\u60f3\u8981\u54ea\u4e00\u5f20");
    });

    it("does not rewrite normal wide markdown tables", () => {
        renderConversation({
            existingSessionId: "test-session-1",
            initialMessages: [{
                id: "table-normal-1",
                role: "assistant",
                content: "| \u8d44\u6599\u6765\u6e90\u4e0e\u5904\u7406\u8bf4\u660e | \u6587\u4ef6\u540d | \u5927\u5c0f |\n| --- | --- | --- |\n| \u5b66\u6821\u76f8\u518c | \u7b2c1\u6559\u5b66\u697c.jpg | 57KB |",
                timestamp: 1,
            }],
        });

        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("thead th")).toHaveLength(3);
        expect(table.querySelector("thead")?.textContent).toContain("\u8d44\u6599\u6765\u6e90");
        expect(screen.queryByTestId("markdown-table-prefix")).toBeNull();
    });

    it("preserves escaped pipes when repairing digital employee tables", () => {
        renderConversation({
            existingSessionId: "test-session-1",
            initialMessages: [{
                id: "table-pipe-1",
                role: "assistant",
                content: "| \u597d\u7684\uff0c\u6211\u6765\u770b\u770b\u4f60\u7684\u76ee\u5f55\u91cc\u6709\u6ca1\u6709\u6559\u5b66\u697c\u7684\u56fe\u7247 | \u6587\u4ef6\u540d | \u5927\u5c0f |\n| --- | --- | --- |\n| \u6559\u5b66\u697c\\|\u5357.jpg | 57KB | |",
                timestamp: 1,
            }],
        });

        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("tbody tr:first-child td")).toHaveLength(2);
        expect(table.querySelector("tbody tr:first-child")?.textContent).toContain("\u6559\u5b66\u697c|\u5357.jpg");
    });

    // --- Utility function tests ---

    describe("formatError", () => {
        it("formats hub_disconnected error in Chinese", () => {
            const err: VEConversationError = { type: "hub_disconnected", message: "" };
            expect(formatError(err, true)).toBe("Hub 连接中断");
        });

        it("formats ve_offline error in English", () => {
            const err: VEConversationError = { type: "ve_offline", message: "" };
            expect(formatError(err, false)).toBe("Digital employee is offline");
        });

        it("formats session_timeout error", () => {
            const err: VEConversationError = { type: "session_timeout", message: "" };
            expect(formatError(err, true)).toBe("会话创建超时（15秒）");
        });

        it("formats send_failed error", () => {
            const err: VEConversationError = { type: "send_failed", message: "" };
            expect(formatError(err, false)).toBe("Message send failed");
        });

        it("includes backend detail for send_failed errors", () => {
            const err: VEConversationError = { type: "send_failed", message: "MESSAGE_DELIVERY_FAILED" };
            expect(formatError(err, true)).toBe("消息发送失败：消息投递失败");
            expect(formatError(err, false)).toBe("Message send failed: MESSAGE_DELIVERY_FAILED");
        });

        it("localizes backend send failure details in Chinese", () => {
            const err: VEConversationError = {
                type: "send_failed",
                message: "send digital employee message: hub returned 502: deliver discussion message to machine-ve: bad gateway",
            };
            expect(formatError(err, true)).toBe("消息发送失败：发送数字员工消息：Hub 返回 502：投递讨论消息到 machine-ve：网关错误");
            expect(formatError({ type: "send_failed", message: "network error" }, true)).toBe("消息发送失败：网络错误");
            expect(formatError({ type: "send_failed", message: "opaque backend failure" }, true)).toBe("消息发送失败：请稍后重试");
        });

        it("formats access confirmation states", () => {
            expect(formatError({ type: "auth_pending", message: "" }, false)).toBe("Waiting for access confirmation");
            expect(formatError({ type: "auth_timeout", message: "expired" }, false)).toBe("Approval timed out. Try again later.");
            expect(formatError({ type: "access_denied", message: "denied" }, false)).toBe("Access was not approved");
            expect(formatError({ type: "access_denied", message: "blocked" }, false)).toBe("This digital employee is unavailable");
        });

        it("classifies per-request confirmation as auth pending", () => {
            expect(classifySessionInitError(new Error("pending_confirmation"))).toBe("auth_pending");
            expect(classifySessionInitError(new Error("hub returned 202: waiting for digital employee owner confirmation"))).toBe("auth_pending");
        });

        it("classifies machine-offline send failures", () => {
            expect(classifySendError(new Error("send digital employee message: hub returned 502: deliver discussion message to machine-ve: machine is offline"))).toBe("ve_offline");
            expect(classifySendError(new Error("Digital employee is offline"))).toBe("ve_offline");
            expect(classifySendError(new Error("network error"))).toBe("hub_disconnected");
        });
    });

    describe("classifyAttachmentType", () => {
        it("classifies image files", () => {
            expect(classifyAttachmentType("photo.png")).toBe("image");
            expect(classifyAttachmentType("pic.jpg")).toBe("image");
            expect(classifyAttachmentType("anim.gif")).toBe("image");
        });

        it("classifies text files", () => {
            expect(classifyAttachmentType("readme.md")).toBe("text");
            expect(classifyAttachmentType("data.json")).toBe("text");
            expect(classifyAttachmentType("main.go")).toBe("text");
        });

        it("classifies document files", () => {
            expect(classifyAttachmentType("report.pdf")).toBe("file");
            expect(classifyAttachmentType("letter.doc")).toBe("file");
            expect(classifyAttachmentType("doc.docx")).toBe("file");
            expect(classifyAttachmentType("budget.xls")).toBe("file");
            expect(classifyAttachmentType("budget.xlsx")).toBe("file");
            expect(classifyAttachmentType("deck.ppt")).toBe("file");
            expect(classifyAttachmentType("deck.pptx")).toBe("file");
        });

        it("classifies unknown extensions as file", () => {
            expect(classifyAttachmentType("data.xyz")).toBe("file");
        });
    });

    describe("binary document attachment routing", () => {
        it("keeps Office/PDF metadata out of the image preview path", () => {
            for (const filename of ["report.pdf", "report.doc", "report.docx", "report.xls", "report.xlsx", "report.ppt", "report.pptx"]) {
                expect(isBinaryDocumentAttachment(filename, "image/png")).toBe(true);
                expect(isImageAttachment({ type: "image", filename, mimeType: "image/png" })).toBe(false);
            }
            expect(isBinaryDocumentAttachment("report.png", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")).toBe(true);
            expect(isImageAttachment({ type: "image", filename: "report.png", mimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document" })).toBe(false);
        });

        it("normalizes mislabelled Office documents as files", () => {
            const attachments = normalizeVEMessageAttachments([{
                type: "image",
                filename: "report.png",
                mime_type: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
                file_url: "/api/ve/files/download/report",
            }]);
            expect(attachments).toHaveLength(1);
            expect(attachments[0].type).toBe("file");
        });
    });

    describe("fileNameFromPath", () => {
        it("extracts file names from native paths", () => {
            expect(fileNameFromPath("D:\\cases\\evidence.pdf")).toBe("evidence.pdf");
            expect(fileNameFromPath("/tmp/report.md")).toBe("report.md");
        });
    });

    describe("formatFileSize", () => {
        it("formats bytes", () => {
            expect(formatFileSize(500)).toBe("500B");
        });

        it("formats kilobytes", () => {
            expect(formatFileSize(2048)).toBe("2.0KB");
        });

        it("formats megabytes", () => {
            expect(formatFileSize(5 * 1024 * 1024)).toBe("5.0MB");
        });
    });

    describe("createSessionWithTimeout", () => {
        it("resolves when promise completes before timeout", async () => {
            const result = await createSessionWithTimeout(
                Promise.resolve({ session_id: "s1" }),
                5000
            );
            expect(result).toEqual({ session_id: "s1" });
        });

        it("clears the timeout timer after a fast session resolves", async () => {
            const result = await createSessionWithTimeout(Promise.resolve("ready"), 5000);

            expect(result).toBe("ready");
            expect(vi.getTimerCount()).toBe(0);
        });

        it("rejects with timeout error when promise takes too long", async () => {
            vi.useRealTimers(); // Need real timers for this test
            const slowPromise = new Promise((resolve) => setTimeout(resolve, 10000));
            await expect(
                createSessionWithTimeout(slowPromise, 50)
            ).rejects.toThrow("session_timeout");
        });
    });

    // --- Component rendering ---

    describe("session initialization", () => {
        it("renders the conversation view", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-conversation-view")).toBeTruthy();
        });

        it("calls initiateConversation on mount", async () => {
            const { initiate } = renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(initiate).toHaveBeenCalledWith("ve-1");
        });

        it("shows a local intro message for a new VE session with no local history", async () => {
            renderConversation({ lang: "en", veSkillDescription: "contract review" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByTestId("ve-local-intro-badge-local-intro:ve_1").textContent).toBe("Local intro");
            expect(screen.getByText("Hi, I am Test VE.")).toBeTruthy();
            expect(screen.getByText("I am good at: contract review.")).toBeTruthy();
            expect(screen.getByText("You can tell me the goal, context, or expected output and I will get started.")).toBeTruthy();
        });

        it("does not show the local intro for fresh live group sessions", async () => {
            const initiateGroupConversation = vi.fn().mockResolvedValue({ session_id: "group-session-1", ve_id: "ve-1,ve-2", ve_name: "Group" });
            renderConversation({
                lang: "en",
                veSkillDescription: "contract review",
                initiateConversation: vi.fn(),
                initiateGroupConversation,
                participants: [
                    { id: "ve-1", name: "Agent A", online: true },
                    { id: "ve-2", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiateGroupConversation).toHaveBeenCalledWith(["ve-1", "ve-2"]);
            expect(screen.queryByTestId("ve-local-intro-badge-local-intro:ve_1")).toBeNull();
            expect(screen.queryByText("Hi, I am Test VE.")).toBeNull();
        });

        it("notifies parent when a session id is established", async () => {
            const onSessionIdChange = vi.fn();
            renderConversation({ onSessionIdChange });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(onSessionIdChange).toHaveBeenCalledWith("test-session-1");
        });

        it("shows error banner on session creation failure", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error("offline"));
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-error-banner")).toBeTruthy();
        });

        it("shows waiting state when first access needs confirmation", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error("pending_confirmation"));
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("等待对方确认");
        });

        it("shows timeout when pending access expires before approval", async () => {
            const expiresAt = new Date(Date.now() + 1000).toISOString();
            const initiate = vi.fn().mockRejectedValue(new Error(`pending_confirmation request_id=req-timeout expires_at=${expiresAt}`));
            renderConversation({ initiateConversation: initiate, lang: "en" });
            await act(async () => { await Promise.resolve(); });
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("Waiting for access confirmation");

            await act(async () => { vi.advanceTimersByTime(1001); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("Approval timed out");
        });

        it("honors JSON retry_after_ms in pending access errors", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error('{"status":"pending_confirmation","retry_after_ms":1000}'));
            renderConversation({ initiateConversation: initiate, lang: "en" });
            await act(async () => { await Promise.resolve(); });
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("Waiting for access confirmation");

            await act(async () => { vi.advanceTimersByTime(1001); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("Approval timed out");
        });

        it("retries session creation after access is allowed", async () => {
            const initiate = vi
                .fn()
                .mockRejectedValueOnce(new Error("pending_confirmation"))
                .mockResolvedValueOnce({ session_id: "allowed-session", ve_id: "ve-1", ve_name: "Test VE" });
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });
            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-1", decision: "allow_once", status: "allowed" } });
            });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(initiate).toHaveBeenCalledTimes(2);
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
        });

        it("does not recreate an existing session on duplicate access allow events", async () => {
            const { initiate } = renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-1", decision: "allow_once", status: "allowed" } });
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(1);
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
        });

        it("coalesces rapid duplicate access allow retries while session creation is pending", async () => {
            let resolveAllowed!: (value: { session_id: string; ve_id: string; ve_name: string }) => void;
            const allowedSession = new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => {
                resolveAllowed = resolve;
            });
            const initiate = vi
                .fn()
                .mockRejectedValueOnce(new Error("pending_confirmation"))
                .mockReturnValueOnce(allowedSession);
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-1", decision: "allow_once", status: "allowed" } });
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-1", decision: "allow_once", status: "allowed" } });
            });

            expect(initiate).toHaveBeenCalledTimes(2);
            resolveAllowed({ session_id: "allowed-session", ve_id: "ve-1", ve_name: "Test VE" });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(initiate).toHaveBeenCalledTimes(2);
        });

        it("matches access result by target machine id", async () => {
            const initiate = vi
                .fn()
                .mockRejectedValueOnce(new Error("pending_confirmation"))
                .mockResolvedValueOnce({ session_id: "machine-session", ve_id: "ve_machine-a", ve_name: "Machine VE" });
            renderConversation({ veId: "machine-a", initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve_machine-a", target_machine_id: "machine-a", decision: "allow_once", status: "allowed" } });
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(2);
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
        });

        it("matches machine id auth result when opened by generated ve id", async () => {
            const initiate = vi
                .fn()
                .mockRejectedValueOnce(new Error("pending_confirmation"))
                .mockResolvedValueOnce({ session_id: "generated-session", ve_id: "ve_machine-a", ve_name: "Machine VE" });
            renderConversation({ veId: "ve_machine-a", initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_machine_id: "machine-a", decision: "allow_once", status: "allowed" } });
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(2);
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
        });

        it("matches machine id auth result when opened by ve dash alias", async () => {
            const initiate = vi
                .fn()
                .mockRejectedValueOnce(new Error("pending_confirmation"))
                .mockResolvedValueOnce({ session_id: "generated-session", ve_id: "ve-machine-a", ve_name: "Machine VE" });
            renderConversation({ veId: "ve-machine-a", initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_machine_id: "machine-a", decision: "allow_once", status: "allowed" } });
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(2);
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
        });

        it("ignores access result events that do not target this digital employee", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error("pending_confirmation"));
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { decision: "allow_once", status: "allowed" } });
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-other", decision: "allow_once", status: "allowed" } });
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("等待对方确认");
        });

        it("keeps access denied when a stale session creation resolves after denial", async () => {
            let resolveSession!: (value: { session_id: string; ve_id: string; ve_name: string }) => void;
            const pendingSession = new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => {
                resolveSession = resolve;
            });
            const initiate = vi.fn().mockReturnValueOnce(pendingSession);
            const onSessionIdChange = vi.fn();
            renderConversation({ initiateConversation: initiate, onSessionIdChange });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-1", decision: "deny", status: "denied" } });
            });
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("访问未通过");

            resolveSession({ session_id: "stale-session", ve_id: "ve-1", ve_name: "Test VE" });
            await act(async () => { await Promise.resolve(); });

            expect(onSessionIdChange).not.toHaveBeenCalledWith("stale-session");
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("访问未通过");
        });

        it("shows timeout when backend reports expired access request", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error("pending_confirmation"));
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:auth_result")?.({ payload: { target_ve_id: "ve-1", decision: "timeout", status: "expired" } });
            });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("对方未及时同意");
        });

        it("shows timeout error when session creation exceeds 15s", async () => {
            // Use a promise that never resolves to simulate timeout
            const initiate = vi.fn().mockImplementation(
                () => new Promise(() => {}) // never resolves
            );
            renderConversation({ initiateConversation: initiate });
            // Advance past the 15s timeout
            await act(async () => { vi.advanceTimersByTime(15100); });
            expect(screen.getByTestId("ve-error-banner")).toBeTruthy();
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("超时");
        });
    });

    // --- Message sending ---

    describe("message sending", () => {
        it("sends message on Enter key", async () => {
            const { send } = renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Hello VE" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(send).toHaveBeenCalledWith("test-session-1", "Hello VE");
        });

        it("ignores duplicate Enter presses while a connected send is in flight", async () => {
            let resolveSend: (() => void) | undefined;
            const send = vi.fn(() => new Promise<void>((resolve) => { resolveSend = resolve; }));
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Send once" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            fireEvent.keyDown(textarea, { key: "Enter" });

            expect(send).toHaveBeenCalledTimes(1);
            await act(async () => { resolveSend?.(); });
        });

        it("ignores duplicate Enter presses while queueing before session ready", async () => {
            let resolveInit: (value: { session_id: string; ve_id: string; ve_name: string }) => void = () => {};
            const initiate = vi.fn(() => new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveInit = resolve; }));
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ initiateConversation: initiate, sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Queue once" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => {
                resolveInit({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
                await vi.runOnlyPendingTimersAsync();
            });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getAllByText("Queue once")).toHaveLength(1);
        });

        it("moves recoverable send failures back to the visible queue and reconnects", async () => {
            const initiate = vi
                .fn()
                .mockResolvedValue({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
            const send = vi.fn().mockRejectedValue(new Error("network error"));
            renderConversation({ existingSessionId: "test-session-1", initiateConversation: initiate, sendMessage: send, lang: "en" });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Retry me" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Retry me");
            expect(screen.getByText(/Reconnecting \(1\/5\)/)).toBeTruthy();

            await act(async () => { await vi.advanceTimersByTimeAsync(2000); });

            expect(initiate).toHaveBeenCalledTimes(1);
        });

        it("keeps attachment chips when a recoverable attachment send failure is requeued", async () => {
            (SelectAIAssistantFiles as any).mockResolvedValueOnce(["D:\\cases\\retry.pdf"]);
            const sendWithAttachments = vi.fn().mockRejectedValue(new Error("hub returned 503: service unavailable"));
            renderConversation({ existingSessionId: "test-session-1", sendMessageWithAttachments: sendWithAttachments, lang: "en" });

            await act(async () => {
                fireEvent.click(screen.getByTestId("ve-attach-button"));
                await Promise.resolve();
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Retry attachment" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await Promise.resolve(); });

            expect(sendWithAttachments).toHaveBeenCalledWith("test-session-1", "Retry attachment", ["D:\\cases\\retry.pdf"]);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Retry attachment");
            const queuedEditButton = screen.getByTestId(/^edit-btn-/);
            fireEvent.click(queuedEditButton);
            expect(screen.getByText("retry.pdf")).toBeTruthy();
        });

        it("queues the next user input until the current assistant stream ends", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            expect(send).toHaveBeenCalledTimes(1);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "First turn");

            fireEvent.change(textarea, { target: { value: "Second turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getAllByText("Second turn").length).toBeGreaterThan(0);

            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second turn");
        });

        it("shows reasoning while the answer is still streaming and keeps the wait alive", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Slow reply" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "\x01先看资料" });
            });
            expect(screen.getByTestId("assistant-reasoning-label").textContent).toContain("正在思考");
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("先看资料");
            expect(screen.getByTestId("ve-thinking-indicator")).toBeTruthy();
            expect(screen.getByTestId("ve-thinking-indicator").contains(screen.getByTestId("ve-live-reasoning"))).toBe(false);

            await act(async () => { await vi.advanceTimersByTimeAsync(80_000); });
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "再核对" });
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(80_000); });
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("再核对");

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "\x01private" });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "答案" });
            });
            await flushStreamBurst();
            const indicator = screen.getByTestId("ve-streaming-indicator");
            const live = screen.getByTestId("ve-live-reasoning");
            expect(indicator.textContent).toContain("答案");
            expect(indicator.textContent).not.toContain("private");
            expect(live.textContent).toContain("先看资料");
            expect(indicator.contains(live)).toBe(true);
            const bubble = screen.getByTestId("ve-streaming-content");
            expect(live.compareDocumentPosition(bubble) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
            const streamingText = indicator.textContent || "";
            expect(streamingText.indexOf("Test VE")).toBeLessThan(streamingText.indexOf("先看资料"));
            expect(streamingText.indexOf("先看资料")).toBeLessThan(streamingText.indexOf("答案"));

            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", content: "答案" });
            });
            expect(screen.getByTestId("assistant-reasoning-label").textContent).toContain("思考过程");
            expect(screen.getByText("答案")).toBeTruthy();
            expect(screen.getByText("先看资料再核对")).toBeTruthy();
        });

        it("coalesces a reasoning burst and flushes the tail before the answer settles", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "先看" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "资料" });
            });
            const live = screen.getByTestId("ve-live-reasoning");
            expect(live.textContent).toContain("先看");
            expect(live.textContent).not.toContain("资料");

            await flushStreamBurst();
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("先看资料");

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "再" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "核对" });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "答案" });
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", content: "答案" });
            });
            expect(screen.getByText("先看资料再核对")).toBeTruthy();
            expect(screen.getByText("答案")).toBeTruthy();
            expect(screen.queryByTestId("ve-live-reasoning")).toBeNull();
        });

        it("keeps a buffered reasoning tail in the persistence snapshot", async () => {
            const ref = createRef<VEConversationHandle>();
            const { unmount } = render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "先看" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "资料" });
            });
            const handle = ref.current;
            unmount();

            const saved = handle?.getState().messages ?? [];
            expect(saved.some((message) => message.reasoning === "先看资料")).toBe(true);
        });

        it("does not concatenate thoughts from two employees", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
            });
            await flushStreamBurst();

            const live = screen.getByTestId("ve-live-reasoning");
            expect(live.textContent).toContain("B想");
            expect(live.textContent).not.toContain("A想");
            expect(live.textContent).toContain("正在思考");
            expect(screen.getByText("A想")).toBeTruthy();
            expect(screen.getAllByTestId("assistant-reasoning-label").some((label) => label.textContent?.includes("思考过程"))).toBe(true);
        });

        it("appends reasoning across sender id aliases", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve_a", text: "再" });
            });
            await flushStreamBurst();

            expect(screen.getAllByTestId("assistant-reasoning-label")).toHaveLength(1);
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("A再");
        });

        it("parks another employee's thought until that employee answers", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A says" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
            });
            await flushStreamBurst();
            const live = screen.getByTestId("ve-live-reasoning");
            expect(live.textContent).toContain("A想");
            expect(live.textContent).not.toContain("B想");

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B says" });
            });
            await flushStreamBurst();
            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("Agent B");
            expect(indicator.textContent).toContain("B想");
            expect(indicator.textContent).toContain("B says");
            expect(indicator.textContent).not.toContain("A想");
            expect(screen.getByText("A想")).toBeTruthy();
            expect(screen.getByText("A says")).toBeTruthy();
        });

        it("keeps waiting when another employee is still thinking", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            expect(send).toHaveBeenCalledTimes(1);

            fireEvent.change(textarea, { target: { value: "Second" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            expect(send).toHaveBeenCalledTimes(1);

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A says" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-a", content: "A says" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second");
            const live = screen.getByTestId("ve-live-reasoning");
            expect(live.textContent).toContain("B想");
            expect(live.textContent).toContain("正在思考");
            expect(screen.getByTestId("ve-thinking-indicator")).toBeTruthy();
            const aMessage = screen.getByText("A says").closest(".mc-ve-message");
            expect(aMessage?.textContent).toContain("A想");
            expect(aMessage?.textContent).not.toContain("B想");
            expect(screen.getAllByTestId("assistant-reasoning-label").some((label) => label.textContent?.includes("思考过程"))).toBe(true);

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B says" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-b", content: "B says" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second");
            const bMessage = screen.getByText("B says").closest(".mc-ve-message");
            expect(bMessage?.textContent).toContain("B想");
            expect(bMessage?.textContent).not.toContain("A想");
            expect(screen.queryByTestId("ve-live-reasoning")).toBeNull();
        });

        it("does not close the employee who is still speaking when another employee finishes", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            fireEvent.change(textarea, { target: { value: "Second" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A opening" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B opening" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "再" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-a", content: "A opening plus the rest" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second");
            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("B opening");
            expect(indicator.textContent).toContain("B想");
            expect(indicator.textContent).not.toContain("A想");
            const list = screen.getByTestId("ve-message-list");
            expect(list.textContent).toContain("A opening plus the rest");
            expect(list.textContent).toContain("A想再");

            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-b", content: "B opening done" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second");
            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            const bMessage = screen.getByText("B opening done").closest(".mc-ve-message");
            expect(bMessage?.textContent).toContain("B想");
        });

        it("continues an employee answer when their later tokens arrive while someone else is speaking", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            fireEvent.change(textarea, { target: { value: "Second" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "Hello " });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B says" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "world and more" });
            });
            await flushStreamBurst();

            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("Hello world and more");
            const parked = Array.from(document.querySelectorAll(".mc-ve-message:not(.mc-ve-message--streaming)")).map((el) => el.textContent || "");
            expect(parked.some((text) => text.includes("B says"))).toBe(true);
            expect(parked.some((text) => text.trim() === "Hello" || text.includes("Hello ") && !text.includes("world and more"))).toBe(false);

            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-a",
                    content: "Hello world and more, and that is the end of it.",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second");
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("B says");
            const afterA = Array.from(document.querySelectorAll(".mc-ve-message:not(.mc-ve-message--streaming)")).map((el) => el.textContent || "");
            expect(afterA.filter((text) => text.includes("Hello world and more, and that is the end of it."))).toHaveLength(1);
            expect(afterA.some((text) => text.includes("Hello ") && !text.includes("and that is the end"))).toBe(false);

            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-b",
                    content: "B says and finishes the reply",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second");
            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            const done = Array.from(document.querySelectorAll(".mc-ve-message")).map((el) => el.textContent || "");
            expect(done.filter((text) => text.includes("B says and finishes the reply"))).toHaveLength(1);
            expect(done.filter((text) => text.includes("Hello world and more, and that is the end of it."))).toHaveLength(1);
        });

        it("resumes the employee who was just interrupted when another employee finishes", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                    { id: "ve-c", name: "Agent C", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            fireEvent.change(textarea, { target: { value: "Second" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A one " });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B one" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A two" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-c", from_name: "Agent C", content: "C speaks" });
            });
            await flushStreamBurst();

            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("C speaks");
            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-c",
                    from_name: "Agent C",
                    content: "C speaks and finishes",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second");
            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("Agent A");
            expect(indicator.textContent).toContain("A one A two");
            expect(indicator.textContent).not.toContain("B one");
            const parked = Array.from(document.querySelectorAll(".mc-ve-message:not(.mc-ve-message--streaming)")).map((el) => el.textContent || "");
            expect(parked.some((text) => text.includes("B one"))).toBe(true);
            expect(parked.some((text) => text.includes("A one"))).toBe(false);
            expect(parked.filter((text) => text.includes("C speaks and finishes"))).toHaveLength(1);

            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-a",
                    content: "A one A two and finishes",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            const afterA = screen.getByTestId("ve-streaming-indicator");
            expect(afterA.textContent).toContain("B one");
            expect(afterA.textContent).not.toContain("A one");
            const settled = Array.from(document.querySelectorAll(".mc-ve-message:not(.mc-ve-message--streaming)")).map((el) => el.textContent || "");
            expect(settled.filter((text) => text.includes("A one A two and finishes"))).toHaveLength(1);
            expect(settled.filter((text) => text.includes("C speaks and finishes"))).toHaveLength(1);

            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-b",
                    content: "B one and finishes",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second");
            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            const done = Array.from(document.querySelectorAll(".mc-ve-message")).map((el) => el.textContent || "");
            expect(done.filter((text) => text.includes("A one A two and finishes"))).toHaveLength(1);
            expect(done.filter((text) => text.includes("B one and finishes"))).toHaveLength(1);
            expect(done.filter((text) => text.includes("C speaks and finishes"))).toHaveLength(1);
        });

        it("continues a restored partial answer in the same bubble", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                initialMessages: [
                    { id: "u1", role: "user", content: "问", timestamp: 1 },
                    { id: "a1", role: "assistant", content: "Hello ", timestamp: 2, fromId: "ve-a", fromName: "Agent A", pendingAnswer: true },
                ],
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                ],
            });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "world and more" });
            });
            await flushStreamBurst();

            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("Hello world and more");
            const parked = Array.from(document.querySelectorAll(".mc-ve-message:not(.mc-ve-message--streaming)")).map((el) => el.textContent || "");
            expect(parked.some((text) => text.includes("Hello ") && !text.includes("world and more"))).toBe(false);

            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-a",
                    content: "Hello world and more, and that is the end of it.",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            const done = Array.from(document.querySelectorAll(".mc-ve-message")).map((el) => el.textContent || "");
            expect(done.filter((text) => text.includes("Hello world and more, and that is the end of it."))).toHaveLength(1);
            expect(done.some((text) => text.includes("Hello ") && !text.includes("and that is the end"))).toBe(false);
        });

        it("arms the silence window again after the open speaker finishes during a tool", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "accepted" });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A says" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "tool_start", name: "knowledge_search" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-a", content: "A says" });
            });

            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("B想");
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("暂无响应");
            expect(screen.queryByTestId("ve-live-reasoning")).toBeNull();
            expect(screen.getByText("B想")).toBeTruthy();
            expect(screen.getAllByTestId("assistant-reasoning-label").some((label) => label.textContent?.includes("思考过程"))).toBe(true);
        });

        it("keeps an earlier answer when another employee finishes during this turn", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                initialMessages: [
                    { id: "old-user", role: "user", content: "昨天的问题", timestamp: 1 },
                    { id: "old-a", role: "assistant", content: "old answer", timestamp: 2, fromId: "ve-a", fromName: "Agent A" },
                ],
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "今天的问题" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });
            fireEvent.change(textarea, { target: { value: "Second" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B opening" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-a",
                    from_name: "Agent A",
                    content: "brand new answer from employee A",
                });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second");
            const bubbles = Array.from(document.querySelectorAll(".mc-ve-message")).map((el) => el.textContent || "");
            expect(bubbles.some((text) => text.includes("old answer") && !text.includes("brand new answer"))).toBe(true);
            expect(bubbles.some((text) => text.includes("brand new answer from employee A") && !text.includes("old answer"))).toBe(true);
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("B opening");
        });

        it("keeps the silence window disarmed while the employee still waited on is inside a tool", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessage: send,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "accepted" });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A says" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "tool_start", name: "knowledge_search", from_id: "ve-b" });
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "accepted", from_id: "ve-a" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-a", content: "A says" });
            });

            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("B想");
            expect(screen.getByTestId("ve-activity-status").textContent).toContain("正在查阅资料");
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });

            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("B想");
            expect(screen.getByTestId("ve-activity-status").textContent).toContain("正在查阅资料");

            act(() => {
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "tool_done", name: "knowledge_search", from_id: "ve-a" });
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("B想");

            act(() => {
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "tool_done", name: "knowledge_search", from_id: "ve-b" });
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("暂无响应");
            expect(screen.queryByTestId("ve-live-reasoning")).toBeNull();
            expect(screen.getByText("B想")).toBeTruthy();
            expect(screen.getAllByTestId("assistant-reasoning-label").some((label) => label.textContent?.includes("思考过程"))).toBe(true);
        });

        it("arms the silence window when the employee inside a tool finishes while someone else is still speaking", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "accepted" });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-b", from_name: "Agent B", content: "B opening" });
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "tool_start", name: "knowledge_search", from_id: "ve-a" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    from_id: "ve-a",
                    from_name: "Agent A",
                    content: "brand new answer from employee A",
                });
            });

            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("B opening");
            expect(screen.queryByTestId("ve-error-banner")).toBeNull();
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("暂无响应");
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("B opening");
            const bubbles = Array.from(document.querySelectorAll(".mc-ve-message")).map((el) => el.textContent || "");
            expect(bubbles.some((text) => text.includes("brand new answer from employee A"))).toBe(true);
        });

        it("settles every parked thought when more than one employee is still unspoken", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                    { id: "ve-c", name: "Agent C", online: true },
                ],
            });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", from_id: "ve-a", from_name: "Agent A", content: "A says" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-a", text: "A想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-b", text: "B想" });
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", from_id: "ve-c", text: "C想" });
            });
            await flushStreamBurst();
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", from_id: "ve-a", content: "A says" });
            });

            expect(screen.queryByTestId("ve-live-reasoning")).toBeNull();
            const aMessage = screen.getByText("A says").closest(".mc-ve-message");
            expect(aMessage?.textContent).toContain("A想");
            expect(aMessage?.textContent).not.toContain("B想");
            expect(aMessage?.textContent).not.toContain("C想");
            expect(screen.getByText("B想")).toBeTruthy();
            expect(screen.getByText("C想")).toBeTruthy();
            expect(screen.getAllByTestId("assistant-reasoning-label").every((label) => label.textContent?.includes("思考过程"))).toBe(true);
        });

        it("settles a reasoning-only stall as a finished thought when the silence gate fires", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Silent thought" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:reasoning")?.({ session_id: "test-session-1", text: "先看资料" });
            });
            expect(screen.getByTestId("ve-live-reasoning").textContent).toContain("正在思考");

            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("暂无响应");
            expect(screen.queryByTestId("ve-live-reasoning")).toBeNull();
            expect(screen.queryByTestId("ve-thinking-indicator")).toBeNull();
            expect(screen.getByText("先看资料")).toBeTruthy();
            expect(screen.getByTestId("assistant-reasoning-label").textContent).toContain("思考过程");
        });

        it("shows a thinking hint after sending until a visible response arrives", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Slow reply" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(screen.getByTestId("ve-thinking-indicator").textContent).toContain("思考");

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "First chunk" });
            });

            expect(screen.queryByTestId("ve-thinking-indicator")).toBeNull();
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("First chunk");
        });

        it("shows live pipeline activity and keeps the composer ready for the next turn", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "Slow reply" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "accepted" });
            });
            expect(screen.getByTestId("ve-activity-status").textContent).toContain("正在准备回复");
            expect(textarea.placeholder).toContain("可以继续输入");
            expect((screen.getByTestId("ve-send-button") as HTMLButtonElement).disabled).toBe(true);

            fireEvent.change(textarea, { target: { value: "下一条" } });
            expect((screen.getByTestId("ve-send-button") as HTMLButtonElement).disabled).toBe(false);

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "先看到" });
                eventHandlers.get("ve:activity")?.({ session_id: "test-session-1", phase: "tool_start", name: "knowledge_search" });
            });
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("先看到");
            expect(screen.getByTestId("ve-activity-status").textContent).toContain("正在查阅资料");
            expect(veLiveActivityLabel("routing", "", false)).toBe("Connecting");
        });

        it("follows the streaming tail and leaves a reader who scrolled up", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Slow reply" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            const list = screen.getByTestId("ve-message-list");
            Object.defineProperty(list, "scrollHeight", { configurable: true, value: 500 });
            Object.defineProperty(list, "clientHeight", { configurable: true, value: 100 });
            Object.defineProperty(list, "scrollTop", { configurable: true, writable: true, value: 0 });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "先看到" });
            });
            expect(list.scrollTop).toBe(500);

            list.scrollTop = 0;
            fireEvent.wheel(list, { deltaY: -40 });
            fireEvent.scroll(list);
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "还在写" });
            });
            expect(list.scrollTop).toBe(0);
        });

        it("shows a timeout reason and releases the waiting state when the employee is silent", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Silent reply" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(screen.getByTestId("ve-thinking-indicator")).toBeTruthy();
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });

            expect(screen.getByTestId("ve-error-banner").textContent).toContain("暂无响应");
            expect(screen.queryByTestId("ve-thinking-indicator")).toBeNull();
        });

        it("shows a visible pre-input queue while waiting for the current reply", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            fireEvent.change(textarea, { target: { value: "Second turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second turn");

            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(screen.queryByTestId("ve-queued-message-panel")).toBeNull();
        });

        it("keeps queued input below the previous assistant reply in the transcript", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            fireEvent.change(textarea, { target: { value: "Second turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            const messageListBeforeEnd = screen.getByTestId("ve-message-list");
            expect(messageListBeforeEnd.textContent).toContain("First turn");
            expect(messageListBeforeEnd.textContent).not.toContain("Second turn");
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second turn");

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "Reply one" });
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });
            await act(async () => { await Promise.resolve(); });

            const transcript = screen.getByTestId("ve-message-list").textContent || "";
            expect(transcript.indexOf("First turn")).toBeLessThan(transcript.indexOf("Reply one"));
            expect(transcript.indexOf("Reply one")).toBeLessThan(transcript.indexOf("Second turn"));
        });

        it("drains multiple queued inputs one reply boundary at a time", async () => {
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            fireEvent.change(textarea, { target: { value: "Second turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            fireEvent.change(textarea, { target: { value: "Third turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId("ve-message-list").textContent).not.toContain("Second turn");
            expect(screen.getByTestId("ve-message-list").textContent).not.toContain("Third turn");
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Second turn");
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Third turn");

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "Reply one" });
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second turn");
            expect(screen.getByTestId("ve-message-list").textContent).toContain("Second turn");
            expect(screen.getByTestId("ve-message-list").textContent).not.toContain("Third turn");
            expect(screen.getByTestId("ve-queued-message-panel").textContent).toContain("Third turn");

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "Reply two" });
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });
            await act(async () => { await Promise.resolve(); });

            const transcript = screen.getByTestId("ve-message-list").textContent || "";
            expect(send).toHaveBeenCalledTimes(3);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Third turn");
            expect(transcript.indexOf("Reply one")).toBeLessThan(transcript.indexOf("Second turn"));
            expect(transcript.indexOf("Reply two")).toBeLessThan(transcript.indexOf("Third turn"));
            expect(screen.queryByTestId("ve-queued-message-panel")).toBeNull();
        });

        it("does not re-arm the response gate when stream end arrives before send resolves", async () => {
            let resolveFirstSend: (() => void) | undefined;
            const send = vi
                .fn()
                .mockImplementationOnce(() => new Promise<void>((resolve) => { resolveFirstSend = resolve; }))
                .mockResolvedValue(undefined);
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });
            await act(async () => { resolveFirstSend?.(); });

            fireEvent.change(textarea, { target: { value: "Second turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-1", "Second turn");
        });

        it("does not update queue state after unmounting with an in-flight send", async () => {
            let resolveSend: (() => void) | undefined;
            const send = vi.fn(() => new Promise<void>((resolve) => { resolveSend = resolve; }));
            const { unmount } = renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "In flight" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            unmount();
            await act(async () => { resolveSend?.(); });

            expect(send).toHaveBeenCalledTimes(1);
        });

        it("releases queued input after reconnecting from an interrupted assistant stream", async () => {
            const initiate = vi
                .fn()
                .mockResolvedValueOnce({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" })
                .mockResolvedValueOnce({ session_id: "test-session-2", ve_id: "ve-1", ve_name: "Test VE" });
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ initiateConversation: initiate, sendMessage: send });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "First turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "Partial" });
            });
            expect(screen.getByTestId("ve-streaming-indicator")).toBeTruthy();

            act(() => {
                eventHandlers.get("ve:disconnected")?.({ session_id: "test-session-1" });
            });
            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();

            fireEvent.change(textarea, { target: { value: "Second turn" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => {
                vi.advanceTimersByTime(2000);
                await vi.runOnlyPendingTimersAsync();
            });

            expect(send).toHaveBeenCalledTimes(2);
            expect(send).toHaveBeenLastCalledWith("test-session-2", "Second turn");
        });



        it("closes an open mention popover when the live chat becomes read-only", () => {
            const props = {
                existingSessionId: "test-session-1",
                lang: "en",
                participants: [{ id: "ve-a", name: "Agent A", online: true }],
            } satisfies Partial<VEConversationViewProps>;
            const { rerender } = renderConversation(props);

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "@", selectionStart: 1 } });
            expect(screen.getByTestId("mention-popover")).toBeTruthy();

            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    readOnly={true}
                    {...props}
                />
            );

            expect(screen.queryByTestId("mention-popover")).toBeNull();
        });

        it("ignores external mention inserts in read-only mode", () => {
            renderConversation({
                existingSessionId: "test-session-1",
                readOnly: true,
                participants: [{ id: "ve-a", name: "Agent A", online: true }],
                externalMentionInsert: { name: "Agent A", timestamp: 1 },
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            act(() => { vi.runOnlyPendingTimers(); });

            expect(textarea.value).toBe("");
            expect(screen.queryByTestId("mention-popover")).toBeNull();
        });

        it("shows participant suggestions when typing @ in a group chat", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                lang: "en",
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "@", selectionStart: 1 } });

            expect(screen.getByTestId("mention-popover")).toBeTruthy();
            expect(screen.getByTestId("mention-item-ve-a")).toBeTruthy();
            expect(screen.getByTestId("mention-item-local-maclaw")).toBeTruthy();
            expect(screen.getByTestId("ai-input-stack").style.overflow).toBe("visible");
            expect(screen.getByTestId("ve-input-area").style.overflow).toBe("visible");
            expect(screen.getByTestId("ve-input-row").style.overflow).toBe("visible");

            fireEvent.click(screen.getByTestId("mention-item-local-maclaw"));
            expect(textarea.value).toBe("@Local ");
        });

        it("keeps input containers clipped when no mention popover is open", () => {
            renderConversation({
                existingSessionId: "test-session-1",
                lang: "en",
                participants: [{ id: "ve-a", name: "Agent A", online: true }],
            });

            expect(screen.queryByTestId("mention-popover")).toBeNull();
            expect(screen.getByTestId("ai-input-stack").style.overflow).toBe("hidden");
            expect(screen.getByTestId("ve-input-area").style.overflow).toBe("hidden");
            expect(screen.getByTestId("ve-input-row").style.overflow).toBe("hidden");
        });

        it("filters participant suggestions by the current @ query", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                lang: "en",
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "@Loc", selectionStart: 4 } });

            expect(screen.getByTestId("mention-popover")).toBeTruthy();
            expect(screen.getByTestId("mention-item-local-maclaw")).toBeTruthy();
            expect(screen.queryByTestId("mention-item-ve-a")).toBeNull();
        });

        it("does not match @ suggestions by raw participant ids", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                lang: "en",
                participants: [
                    { id: "m_b1821505498d817c", name: "Participant 1", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "@m_b", selectionStart: 4 } });

            expect(screen.queryByTestId("mention-popover")).toBeNull();
        });

        it("selects a participant from the @ popover with Enter instead of sending", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                lang: "en",
                sendGroupMessage,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "@Loc", selectionStart: 4 } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            expect(textarea.value).toBe("@Local ");
            expect(sendGroupMessage).not.toHaveBeenCalled();
        });

        it("does not show @ suggestions for email-like text", async () => {
            renderConversation({
                existingSessionId: "test-session-1",
                lang: "en",
                participants: [{ id: "ve-anna", name: "Anna", online: true }],
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "ops@Anna", selectionStart: 8 } });

            expect(screen.queryByTestId("mention-popover")).toBeNull();
        });

        it("routes localized local AI mention aliases to the local participant", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-a", name: "Agent A", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@本机 AI 请处理" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "@本机 AI 请处理", ["local-maclaw"]);
        });

        it("routes local AI mentions typed as 本地AI", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-a", name: "Agent A", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@本地AI 快速回答" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "@本地AI 快速回答", ["local-maclaw"]);
        });

        it("routes group messages with mentioned participant ids", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            const { send } = renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-a", name: "Agent A", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@Agent A please review" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "@Agent A please review", ["ve-a"]);
            expect(send).not.toHaveBeenCalled();
        });

        it("leaves unmentioned follow-ups untargeted so Hub owns default reply routing", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@Local inspect" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            fireEvent.change(textarea, { target: { value: "continue" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(sendGroupMessage).toHaveBeenNthCalledWith(1, "test-session-1", "@Local inspect", ["local-maclaw"]);
            expect(sendGroupMessage).toHaveBeenNthCalledWith(2, "test-session-1", "continue", []);
        });

        it("leaves unresolved mention follow-ups untargeted for Hub routing", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@Local inspect" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            fireEvent.change(textarea, { target: { value: "@unknown continue" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            fireEvent.change(textarea, { target: { value: "continue again" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(sendGroupMessage).toHaveBeenNthCalledWith(1, "test-session-1", "@Local inspect", ["local-maclaw"]);
            expect(sendGroupMessage).toHaveBeenNthCalledWith(2, "test-session-1", "@unknown continue", []);
            expect(sendGroupMessage).toHaveBeenNthCalledWith(3, "test-session-1", "continue again", []);
        });

        it("does not remember an explicit group reply target when sending fails", async () => {
            const sendGroupMessage = vi.fn()
                .mockRejectedValueOnce(new Error("offline"))
                .mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@Local inspect" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            fireEvent.change(textarea, { target: { value: "continue" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(sendGroupMessage).toHaveBeenNthCalledWith(1, "test-session-1", "@Local inspect", ["local-maclaw"]);
            expect(sendGroupMessage).toHaveBeenNthCalledWith(2, "test-session-1", "continue", []);
        });

        it("broadcasts unmentioned group messages when multiple remote digital employees are present", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                veId: "ve-a",
                sendGroupMessage,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "please continue" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "please continue", []);
        });

        it("leaves unmentioned group messages untargeted with one remote digital employee", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                veId: "ve-a",
                sendGroupMessage,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "please continue" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "please continue", []);
        });

        it("leaves original-employee unmentioned messages untargeted for Hub routing", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                veId: "ve_m_anna",
                sendGroupMessage,
                participants: [
                    { id: "m_anna", name: "Anna", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "继续" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "继续", []);
        });

        it("leaves ve-dash alias unmentioned messages untargeted for Hub routing", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                veId: "ve-m_anna",
                sendGroupMessage,
                participants: [
                    { id: "m_anna", name: "Anna", online: true },
                    { id: "local-maclaw", name: "Local", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "continue" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "continue", []);
        });

        it("does not route raw participant ids as @mentions", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            const { send } = renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "m_b1821505498d817c", name: "Participant 1", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@m_b1821505498d817c please review" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "@m_b1821505498d817c please review", []);
        });

        it("does not route partial @mention name matches", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [
                    { id: "ve-ann", name: "Ann", online: true },
                    { id: "ve-anna", name: "Anna", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@Anna please review" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "@Anna please review", ["ve-anna"]);
        });

        it("routes @mentions typed after Chinese text without requiring a leading space", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [{ id: "ve-anna", name: "Anna", online: true }],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "请@Anna看一下" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "请@Anna看一下", ["ve-anna"]);
        });

        it("does not route email-like text as an @mention", async () => {
            const sendGroupMessage = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                sendGroupMessage,
                participants: [{ id: "ve-anna", name: "Anna", online: true }],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "mail Anna at ops@Anna.com" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendGroupMessage).toHaveBeenCalledWith("test-session-1", "mail Anna at ops@Anna.com", []);
        });

        it("adds user message to message list", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Test message" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            const msgList = screen.getByTestId("ve-message-list");
            expect(msgList.textContent).toContain("Test message");
        });

        it("does not send empty messages", async () => {
            const { send } = renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "   " } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(send).not.toHaveBeenCalled();
        });

        it("sends selected native file paths with attachment messages", async () => {
            (SelectAIAssistantFiles as any).mockResolvedValueOnce(["D:\\cases\\evidence.pdf"]);
            const { sendWithAttachments } = renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            fireEvent.click(screen.getByTestId("ve-attach-button"));
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-attachment-preview-bar").textContent).toContain("evidence.pdf");
            expect(screen.getByRole("button", { name: /evidence\.pdf/ })).toBeTruthy();

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "See attachment" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(sendWithAttachments).toHaveBeenCalledWith("test-session-1", "See attachment", ["D:\\cases\\evidence.pdf"]);
        });

        it("preserves group mention routing when sending attachments", async () => {
            (SelectAIAssistantFiles as any).mockResolvedValueOnce(["D:\\cases\\evidence.pdf"]);
            const sendGroupMessageWithAttachments = vi.fn().mockResolvedValue(undefined);
            const sendWithAttachments = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                existingSessionId: "test-session-1",
                sendMessageWithAttachments: sendWithAttachments,
                sendGroupMessageWithAttachments,
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "local-maclaw", name: "本机 AI", online: true },
                ],
            });

            fireEvent.click(screen.getByTestId("ve-attach-button"));
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "@Agent A see attachment" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(sendGroupMessageWithAttachments).toHaveBeenCalledWith("test-session-1", "@Agent A see attachment", ["ve-a"], ["D:\\cases\\evidence.pdf"]);
            expect(sendWithAttachments).not.toHaveBeenCalled();
        });

        it("opens the local path for the user's own sent attachment", async () => {
            (SelectAIAssistantFiles as any).mockResolvedValueOnce(["D:\\cases\\evidence.pdf"]);
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            fireEvent.click(screen.getByTestId("ve-attach-button"));
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "See attachment" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await vi.runAllTimersAsync(); });

            await act(async () => {
                fireEvent.click(screen.getByTestId("ve-att-chip-evidence.pdf"));
                await Promise.resolve();
            });

            expect(OpenFileOrShowInFolder).toHaveBeenCalledWith("D:\\cases\\evidence.pdf");
            expect(GroupDiscussionDownloadAttachment).not.toHaveBeenCalled();
        });


        it("drops queued messages when the chat becomes read-only before session init finishes", async () => {
            let resolveInit: (value: { session_id: string; ve_id: string; ve_name: string }) => void = () => {};
            const initiate = vi.fn(() => new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveInit = resolve; }));
            const send = vi.fn().mockResolvedValue(undefined);
            const props = { initiateConversation: initiate, sendMessage: send } satisfies Partial<VEConversationViewProps>;
            const { rerender } = renderConversation(props);

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Queued then locked" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            expect(screen.getAllByText("Queued then locked").length).toBeGreaterThan(0);

            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    readOnly={true}
                    {...props}
                />
            );

            await act(async () => {
                resolveInit({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
                await vi.runOnlyPendingTimersAsync();
            });

            expect(send).not.toHaveBeenCalled();
        });

        it("does not replay a stale queued message after read-only mode is lifted", async () => {
            let resolveInit: (value: { session_id: string; ve_id: string; ve_name: string }) => void = () => {};
            const initiate = vi.fn(() => new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveInit = resolve; }));
            const send = vi.fn().mockResolvedValue(undefined);
            const props = { initiateConversation: initiate, sendMessage: send } satisfies Partial<VEConversationViewProps>;
            const { rerender } = renderConversation(props);

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Queued then stale" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    readOnly={true}
                    {...props}
                />
            );

            await act(async () => {
                resolveInit({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
                await vi.runOnlyPendingTimersAsync();
            });
            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    existingSessionId="test-session-1"
                    readOnly={false}
                    {...props}
                />
            );
            await act(async () => { await Promise.resolve(); });

            expect(send).not.toHaveBeenCalled();
        });

        it("flushes a message queued before the initial session is ready", async () => {
            let resolveInit: (value: { session_id: string; ve_id: string; ve_name: string }) => void = () => {};
            const initiate = vi.fn(() => new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveInit = resolve; }));
            const send = vi.fn().mockResolvedValue(undefined);
            renderConversation({ initiateConversation: initiate, sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Queued before session" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            expect(send).not.toHaveBeenCalled();
            expect(screen.getAllByText("Queued before session").length).toBeGreaterThan(0);
            await act(async () => {
                resolveInit({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
                await vi.runOnlyPendingTimersAsync();
            });

            expect(send).toHaveBeenCalledWith("test-session-1", "Queued before session");
        });

        it("marks the exact queued message that fails after the session becomes ready", async () => {
            let resolveInit: (value: { session_id: string; ve_id: string; ve_name: string }) => void = () => {};
            const initiate = vi.fn(() => new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveInit = resolve; }));
            const send = vi
                .fn()
                .mockRejectedValueOnce(new Error("first failed"))
                .mockResolvedValueOnce(undefined);
            const { container } = renderConversation({ initiateConversation: initiate, sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "first queued" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            fireEvent.change(textarea, { target: { value: "second queued" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            expect(screen.getAllByText("first queued").length).toBeGreaterThan(0);
            expect(screen.getAllByText("second queued").length).toBeGreaterThan(0);

            await act(async () => {
                resolveInit({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
                await vi.runOnlyPendingTimersAsync();
            });

            const messageNodes = Array.from(container.querySelectorAll('[data-testid^="ve-msg-"]'));
            const firstNode = messageNodes.find((node) => node.textContent?.includes("first queued"));
            const secondNode = messageNodes.find((node) => node.textContent?.includes("second queued"));
            expect(firstNode?.textContent).toContain("发送失败");
            expect(secondNode?.textContent).not.toContain("发送失败");
        });

        it("ignores disconnect events for other sessions", async () => {
            const { initiate } = renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:disconnected")?.({ session_id: "other-session" });
            });
            await act(async () => { vi.advanceTimersByTime(2000); });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            expect(initiate).not.toHaveBeenCalled();
            expect(screen.queryByText(/Reconnecting/)).toBeNull();
        });

        it("coalesces repeated disconnect events into one reconnect timer", async () => {
            const initiate = vi.fn().mockResolvedValue({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
            renderConversation({ existingSessionId: "test-session-1", initiateConversation: initiate, lang: "en" });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:disconnected")?.({ session_id: "test-session-1" });
                eventHandlers.get("ve:disconnected")?.({ session_id: "test-session-1" });
            });
            expect(screen.getByText(/Reconnecting/)).toBeTruthy();
            await act(async () => { vi.advanceTimersByTime(2000); });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(1);
        });

        it("retries reconnect when the first session re-init fails", async () => {
            const initiate = vi
                .fn()
                .mockRejectedValueOnce(new Error("temporary offline"))
                .mockResolvedValueOnce({ session_id: "test-session-1", ve_id: "ve-1", ve_name: "Test VE" });
            renderConversation({ existingSessionId: "test-session-1", initiateConversation: initiate });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:disconnected")?.({ session_id: "test-session-1" });
            });

            await act(async () => { vi.advanceTimersByTime(2000); });
            await act(async () => { await Promise.resolve(); });
            expect(initiate).toHaveBeenCalledTimes(1);

            await act(async () => { vi.advanceTimersByTime(4000); });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            expect(initiate).toHaveBeenCalledTimes(2);
        });

        it("preserves selected attachment paths when sending after reconnect", async () => {
            (SelectAIAssistantFiles as any).mockResolvedValueOnce(["D:\\cases\\queued.pdf"]);
            const { initiate, sendWithAttachments } = renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            fireEvent.click(screen.getByTestId("ve-attach-button"));
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            await act(async () => {
                eventHandlers.get("ve:disconnected")?.({ session_id: "test-session-1" });
            });
            const textarea = screen.getByTestId("ve-input-textarea");
            await act(async () => {
                fireEvent.change(textarea, { target: { value: "Queued attachment" } });
                fireEvent.keyDown(textarea, { key: "Enter" });
            });

            expect(sendWithAttachments).not.toHaveBeenCalled();
            await act(async () => { vi.advanceTimersByTime(2000); });
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            expect(initiate).toHaveBeenCalledWith("ve-1");
            expect(sendWithAttachments).toHaveBeenCalledWith("test-session-1", "Queued attachment", ["D:\\cases\\queued.pdf"]);
        });

        it("marks message as failed on send error", async () => {
            const send = vi.fn().mockRejectedValue(new Error("network error"));
            renderConversation({ sendMessage: send });
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Will fail" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-error-banner")).toBeTruthy();
        });

        it("hides the thinking hint when send fails before any response chunk", async () => {
            const send = vi.fn().mockRejectedValue(new Error("network error"));
            renderConversation({ existingSessionId: "test-session-1", sendMessage: send });

            const textarea = screen.getByTestId("ve-input-textarea");
            fireEvent.change(textarea, { target: { value: "Will fail before reply" } });
            fireEvent.keyDown(textarea, { key: "Enter" });
            await act(async () => { await Promise.resolve(); });

            expect(screen.queryByTestId("ve-thinking-indicator")).toBeNull();
            expect(screen.getByTestId("ve-error-banner")).toBeTruthy();
        });
    });

    // --- Streaming ---

    describe("streaming response", () => {
        it("keeps the primary employee avatar visible while a reply streams", async () => {
            renderConversation({ avatarDataURL: avatar });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "Hello" });
            });

            expect(screen.getByTestId("ve-streaming-avatar").getAttribute("src")).toBe(avatar);
        });

        it("shows streaming indicator on stream_chunk event", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    content: "Hello ",
                });
            });

            expect(screen.getByTestId("ve-streaming-indicator")).toBeTruthy();
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("Hello ");
        });

        it("keeps wrapping rules while streaming", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "StreamingWithoutSpacesWithoutSpaces\nsecond line" });
            });

            const bubble = screen.getByTestId("ve-streaming-content") as HTMLElement;
            expect(bubble.style.overflowWrap).toBe("anywhere");
            expect(bubble.style.whiteSpace).toBe("pre-wrap");
            expect(screen.getByText("second line")).toBeTruthy();
            // Name sits above the bubble; corner tail points back at the speaker (AI assistant style).
            const tail = screen.getByTestId("ve-streaming-content-tail");
            expect(tail.getAttribute("data-side")).toBe("left");
            expect(tail.style.top).toBe(`${CHAT_BUBBLE_SIDE_TAIL_TOP}px`);
            expect(tail.style.left).toBe(`${CHAT_BUBBLE_SIDE_TAIL_INSET}px`);
            const indicator = screen.getByTestId("ve-streaming-indicator");
            const nameRow = indicator.firstElementChild as HTMLElement | null;
            expect(nameRow).toBeTruthy();
            expect(nameRow!.compareDocumentPosition(bubble) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        });

        it("normalizes compact emoji headings while streaming", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "晴天" });
            });
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "####\u{1f4c5}明天\n多云" });
            });
            await flushStreamBurst();

            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("晴天");
            // Compact emoji headings normalize to plain heading/list text.
            expect(screen.getByText("明天")).toBeTruthy();
            expect(screen.getByText("多云")).toBeTruthy();
        });

        it("accumulates stream chunks", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "Hello " });
            });
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "world!" });
            });
            await flushStreamBurst();

            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("Hello world!");
        });

        it("keeps the buffered stream tail in the persistence snapshot after unmount", async () => {
            const ref = createRef<VEConversationHandle>();
            const { unmount } = render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "painted prefix " });
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: "buffered tail" });
            });
            const handle = ref.current;
            expect(handle).toBeTruthy();
            unmount();

            const savedMessages = handle!.getState().messages;
            expect(savedMessages).toHaveLength(1);
            expect(savedMessages[0]?.content).toBe("painted prefix buffered tail");
        });

        it("uses legacy chunk when stream content is an empty string", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "", chunk: "legacy chunk" });
            });

            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("legacy chunk");
        });

        it("completes streaming on stream_end event", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "Complete response" });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({});
            });

            // Streaming indicator should be gone
            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            // Message should be in the list
            const msgList = screen.getByTestId("ve-message-list");
            expect(msgList.textContent).toContain("Complete response");
        });

        it("folds a settled ending onto the streamed opening once", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            const shared = "重叠".repeat(40);
            const opening = "甲".repeat(40) + shared;
            const rest = "乙".repeat(20) + "结尾";
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: opening });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", content: shared + rest });
            });
            const text = screen.getByTestId("ve-message-list").textContent || "";
            expect(text).toContain(rest);
            expect(text).not.toContain(`${shared}${shared}`);
            expect(text).not.toContain("…");
        });

        it("keeps a gap when the streamed opening and the settled ending do not meet", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            const opening = "甲".repeat(40);
            const ending = "乙".repeat(40) + "结尾";
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: opening });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", content: ending });
            });
            const text = screen.getByTestId("ve-message-list").textContent || "";
            expect(text).toContain(opening);
            expect(text).toContain("…");
            expect(text).toContain(ending);
        });

        it("does not show the answer twice when the stream keeps a trailing newline", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            const body = `${"甲".repeat(40)}答案`;
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ session_id: "test-session-1", content: `${body}\n` });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1", content: body });
            });
            const text = screen.getByTestId("ve-message-list").textContent || "";
            expect(text).toContain(body);
            expect(text).not.toContain("…");
            expect(text.split(body).length - 1).toBe(1);
        });

        it("surfaces MaClawSrv error details carried by stream_end", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    content: "[系统提示] MaClawSrv 执行失败：LLM provider returned 503",
                });
            });

            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            expect(screen.getByTestId("ve-message-list").textContent).toContain("LLM provider returned 503");
        });

        it("renders attachment-only stream messages", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    content: "",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1", size_bytes: 4096 }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();
            expect(screen.getByTestId("ve-message-list").textContent).toContain("report.pdf");
            expect(screen.getByTestId("ve-att-chip-report.pdf")).toBeTruthy();
            expect(screen.getByTestId("ve-message-list").querySelector('[data-testid^="ve-msg-content-"]')).toBeNull();
        });

        it("shows streamed attachments before the stream ends", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    content: "",
                    attachments: [{ type: "file", filename: "live.pdf", file_url: "/api/ve/files/download/live-1" }],
                });
            });

            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("live.pdf");
            expect(screen.getByTestId("ve-att-chip-live.pdf")).toBeTruthy();
        });

        it("merges multiple streamed attachment chunks into one final message", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    content: "Files ready",
                    attachments: [{ type: "file", filename: "one.pdf", file_url: "/api/ve/files/download/file-1" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    content: "",
                    attachments: [{ type: "file", filename: "two.pdf", file_url: "/api/ve/files/download/file-2" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            expect(screen.getByTestId("ve-message-list").textContent).toContain("Files ready");
            expect(screen.getByTestId("ve-att-chip-one.pdf")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-two.pdf")).toBeTruthy();
        });

        it("renders downloaded image attachments as thumbnails", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "image", filename: "photo.png", file_url: "/api/ve/files/download/img-1", local_path: "D:\\cache\\photo.png" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            await act(async () => {
                await Promise.resolve();
                await Promise.resolve();
            });
            const thumb = screen.getByTestId("ve-att-image-thumb-photo.png") as HTMLImageElement;
            expect(GroupDiscussionAttachmentPreviewDataURL).toHaveBeenCalledWith("test-session-1", "D:\\cache\\photo.png");
            expect(thumb.src).toContain("data:image/png;base64,abc123");
        });

        it("downloads remote image attachments to build thumbnails", async () => {
            (GroupDiscussionDownloadAttachment as any).mockResolvedValueOnce({ local_path: "D:\\cache\\remote-photo.png" });
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "image", filename: "remote-photo.png", file_url: "/api/ve/files/download/img-remote" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            await act(async () => {
                await Promise.resolve();
                await Promise.resolve();
                await Promise.resolve();
            });

            expect(GroupDiscussionDownloadAttachment).toHaveBeenCalledWith("test-session-1", "/api/ve/files/download/img-remote", "remote-photo.png");
            expect(GroupDiscussionAttachmentPreviewDataURL).toHaveBeenCalledWith("test-session-1", "D:\\cache\\remote-photo.png");
            expect(GroupDiscussionAttachmentPreviewDataURL).toHaveBeenCalledTimes(1);
            expect((screen.getByTestId("ve-att-image-thumb-remote-photo.png") as HTMLImageElement).src).toContain("data:image/png;base64,abc123");
        });

        it("does not render remote image file URLs directly before secure preview is ready", async () => {
            let resolvePreview: (value: string) => void = () => undefined;
            (GroupDiscussionDownloadAttachment as any).mockResolvedValueOnce({ local_path: "D:\\cache\\remote-photo.png" });
            (GroupDiscussionAttachmentPreviewDataURL as any).mockImplementation(() => new Promise<string>((resolve) => { resolvePreview = resolve; }));
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "image", filename: "remote-photo.png", file_url: "https://hub.example/api/ve/files/download/img-remote" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            await act(async () => {
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(screen.getByTestId("ve-att-chip-remote-photo.png").getAttribute("title")).toBe("remote-photo.png");
            expect(screen.queryByTestId("ve-att-image-thumb-remote-photo.png")).toBeNull();

            await act(async () => {
                resolvePreview("data:image/png;base64,ready");
                await Promise.resolve();
            });

            expect((screen.getByTestId("ve-att-image-thumb-remote-photo.png") as HTMLImageElement).src).toContain("data:image/png;base64,ready");
        });

        it("opens the cached preview path for remote image attachments", async () => {
            (GroupDiscussionDownloadAttachment as any).mockResolvedValueOnce({ local_path: "D:\\cache\\remote-photo.png" });
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "image", filename: "remote-photo.png", file_url: "/api/ve/files/download/img-remote" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            await act(async () => {
                await Promise.resolve();
                await Promise.resolve();
                await Promise.resolve();
            });
            await act(async () => {
                for (let i = 0; i < 8; i += 1) await Promise.resolve();
            });
            expect(GroupDiscussionAttachmentPreviewDataURL).toHaveBeenCalledWith("test-session-1", "D:\\cache\\remote-photo.png");
            (GroupDiscussionDownloadAttachment as any).mockClear();

            await act(async () => {
                fireEvent.click(screen.getByTestId("ve-att-chip-remote-photo.png"));
                await Promise.resolve();
            });

            expect(GroupDiscussionDownloadAttachment).not.toHaveBeenCalled();
            expect(OpenFileOrShowInFolder).toHaveBeenCalledWith("D:\\cache\\remote-photo.png");
        });

        it("uses a file-type badge for non-image attachments", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            expect(screen.getByTestId("ve-att-chip-report.pdf").textContent).toContain("PDF");
        });

        it("downloads streamed attachments through the authenticated Wails bridge before opening", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            await act(async () => {
                fireEvent.click(screen.getByTestId("ve-att-chip-report.pdf"));
                await Promise.resolve();
            });

            expect(GroupDiscussionDownloadAttachment).toHaveBeenCalledWith("test-session-1", "/api/ve/files/download/file-1", "report.pdf");
            expect(OpenFileOrShowInFolder).toHaveBeenCalledWith("C:\\tmp\\report.pdf");
        });

        it("preserves downloaded local paths when stream end enriches an existing attachment", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1", size_bytes: 4096 }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1", local_path: "D:\\cache\\report.pdf", size_bytes: 4096 }],
                });
            });

            await act(async () => {
                fireEvent.click(screen.getByTestId("ve-att-chip-report.pdf"));
                await Promise.resolve();
            });

            expect(GroupDiscussionDownloadAttachment).not.toHaveBeenCalled();
            expect(OpenFileOrShowInFolder).toHaveBeenCalledWith("D:\\cache\\report.pdf");
        });

        it("merges a local-path-only attachment enrichment without duplicating the chip", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1" }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", local_path: "D:\\cache\\report.pdf" }],
                });
            });

            expect(screen.getAllByTestId("ve-att-chip-report.pdf")).toHaveLength(1);
            await act(async () => {
                fireEvent.click(screen.getByTestId("ve-att-chip-report.pdf"));
                await Promise.resolve();
            });

            expect(GroupDiscussionDownloadAttachment).not.toHaveBeenCalled();
            expect(OpenFileOrShowInFolder).toHaveBeenCalledWith("D:\\cache\\report.pdf");
        });

        it("does not merge same-named streamed attachments when their sizes conflict", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", file_url: "/api/ve/files/download/file-1", size_bytes: 100 }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", local_path: "D:\\cache\\report.pdf", size_bytes: 200 }],
                });
            });

            expect(screen.getAllByTestId("ve-att-chip-report.pdf")).toHaveLength(2);
        });

        it("normalizes malformed attachment metadata without leaking object strings", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: { bad: true }, filename: { bad: true }, file_url: { bad: true }, local_path: { bad: true } }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            const msgList = screen.getByTestId("ve-message-list");
            expect(msgList.textContent).toContain("attachment");
            expect(msgList.textContent).not.toContain("[object Object]");
        });

        it("ignores numeric local paths in streamed attachment metadata", async () => {
            renderConversation({ existingSessionId: "test-session-1" });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({
                    session_id: "test-session-1",
                    attachments: [{ type: "file", filename: "report.pdf", local_path: 12345 }],
                });
            });
            act(() => {
                eventHandlers.get("ve:stream_end")?.({ session_id: "test-session-1" });
            });

            const chip = screen.getByTestId("ve-att-chip-report.pdf") as HTMLButtonElement;
            expect(chip.disabled).toBe(true);
        });

        it("splits live stream output when the responding speaker changes", async () => {
            renderConversation({
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ from_id: "ve-a", from_name: "Agent A", content: "A says hi" });
            });
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ from_id: "ve-b", from_name: "Agent B", content: "B replies" });
            });
            await flushStreamBurst();

            const msgList = screen.getByTestId("ve-message-list");
            expect(msgList.textContent).toContain("Agent A");
            expect(msgList.textContent).toContain("A says hi");
            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("Agent B");
            expect(indicator.textContent).toContain("B replies");
            expect(indicator.textContent).not.toContain("A says hi");
        });

        it("keeps live stream output together across generated sender aliases", async () => {
            renderConversation({
                participants: [
                    { id: "machine-a", name: "Agent A", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ from_id: "ve-machine-a", from_name: "Agent A", content: "alias " });
            });
            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ from_id: "machine-a", from_name: "Agent A", content: "merged" });
            });
            await flushStreamBurst();

            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("alias merged");
            expect(screen.queryByText("alias ")).toBeNull();
        });

        it("uses participant names when stream sender names are raw ids", async () => {
            renderConversation({
                participants: [
                    { id: "m_b1821505498d817c", name: "Contract Bot", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ from_id: "m_b1821505498d817c", from_name: "m_b1821505498d817c", content: "Raw speaker hidden" });
            });
            let indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("Contract Bot");
            expect(indicator.textContent).not.toContain("m_b1821505498d817c");

            act(() => {
                eventHandlers.get("ve:stream_end")?.({});
            });
            const msgList = screen.getByTestId("ve-message-list");
            expect(msgList.textContent).toContain("Contract Bot");
            expect(msgList.textContent).not.toContain("m_b1821505498d817c");
        });

        it("clears stale stream sender identity when an empty stream ends", async () => {
            renderConversation({
                participants: [
                    { id: "ve-a", name: "Agent A", online: true },
                    { id: "ve-b", name: "Agent B", online: true },
                ],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ from_id: "ve-a", from_name: "Agent A", content: "" });
            });
            expect(screen.getByTestId("ve-streaming-indicator").textContent).toContain("Agent A");

            act(() => {
                eventHandlers.get("ve:stream_end")?.({});
            });
            expect(screen.queryByTestId("ve-streaming-indicator")).toBeNull();

            act(() => {
                eventHandlers.get("ve:stream_chunk")?.({ content: "Next" });
            });
            const indicator = screen.getByTestId("ve-streaming-indicator");
            expect(indicator.textContent).toContain("Test VE");
            expect(indicator.textContent).not.toContain("Agent A");
        });
    });

    // --- Error states ---

    describe("error states", () => {
        it("displays hub disconnected error", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error("hub disconnected"));
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("Hub 连接中断");
        });

        it("displays VE offline error", async () => {
            const initiate = vi.fn().mockRejectedValue(new Error("Digital employee is offline"));
            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-error-banner").textContent).toContain("数字员工当前不在线");
        });
    });

    // --- Input area ---

    describe("input area", () => {
        it("renders textarea and send button", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-input-textarea")).toBeTruthy();
            expect(screen.getByTestId("ve-send-button")).toBeTruthy();
        });

        it("keeps the textarea from overlapping the send button", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            const sendButton = screen.getByTestId("ve-send-button") as HTMLButtonElement;

            expect(textarea.style.boxSizing).toBe("border-box");
            expect(sendButton.style.flexShrink).toBe("0");
            expect(sendButton.style.minWidth).toBe("54px");
        });

        it("renders attachment button", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.getByTestId("ve-attach-button")).toBeTruthy();
        });

        it("clears input after sending", async () => {
            renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "Hello" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(textarea.value).toBe("");
        });

        it("clears typed text with the clear input button without sending", async () => {
            const { send, sendWithAttachments } = renderConversation();
            await act(async () => { await vi.runAllTimersAsync(); });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "Draft for VE" } });
            fireEvent.click(screen.getByTestId("ai-clear-input"));

            expect(textarea.value).toBe("");
            expect(send).not.toHaveBeenCalled();
            expect(sendWithAttachments).not.toHaveBeenCalled();
        });

        it("syncs a late existing session id into the mounted view", async () => {
            const ref = createRef<VEConversationHandle>();
            const initiate = vi.fn().mockResolvedValue({ session_id: "created-session", ve_id: "ve-1", ve_name: "Test VE" });
            const { rerender } = render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    initialOnlineStatus="offline"
                    initiateConversation={initiate}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                />
            );

            expect(ref.current?.getState().sessionId).toBeNull();
            rerender(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    initialOnlineStatus="offline"
                    existingSessionId="history-session"
                    initiateConversation={initiate}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                />
            );

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(initiate).not.toHaveBeenCalled();
            expect(ref.current?.getState().sessionId).toBe("history-session");
        });

        it("syncs initial online status changes after the mounted tab metadata updates", async () => {
            const initiate = vi.fn().mockResolvedValue({ session_id: "created-session", ve_id: "ve-1", ve_name: "Test VE" });
            const props = {
                veId: "ve-1",
                veName: "Test VE",
                theme: mockTheme,
                lang: "zh",
                initiateConversation: initiate,
                sendMessage: vi.fn(),
                sendMessageWithAttachments: vi.fn(),
            } satisfies VEConversationViewProps;
            const { rerender } = render(<VEConversationView {...props} initialOnlineStatus="offline" />);

            expect((screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement).disabled).toBe(true);
            expect(initiate).not.toHaveBeenCalled();

            rerender(<VEConversationView {...props} initialOnlineStatus="online" />);
            await act(async () => { await vi.runOnlyPendingTimersAsync(); });

            expect((screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement).disabled).toBe(false);
            expect(initiate).toHaveBeenCalledTimes(1);
        });

        it("does not flip a known offline VE back online when metadata becomes unknown", async () => {
            const props = {
                veId: "ve-1",
                veName: "Test VE",
                theme: mockTheme,
                lang: "zh",
                existingSessionId: "test-session-1",
                initiateConversation: vi.fn(),
                sendMessage: vi.fn(),
                sendMessageWithAttachments: vi.fn(),
            } satisfies VEConversationViewProps;
            const { rerender } = render(<VEConversationView {...props} initialOnlineStatus="offline" />);

            expect((screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement).disabled).toBe(true);
            rerender(<VEConversationView {...props} />);
            await act(async () => { await Promise.resolve(); });

            expect((screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement).disabled).toBe(true);
        });

        it("loads saved messages when opening a digital employee session", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    { id: "m1", from_id: "human-1", from_name: "Me", kind: "statement", content: "之前的问题", created_at: "2026-05-01T00:00:00Z" },
                    { id: "m2", from_id: "ve-1", from_name: "Test VE", kind: "stream_chunk", content: "历史", created_at: "2026-05-01T00:00:01Z" },
                    { id: "m3", from_id: "ve-1", from_name: "Test VE", kind: "stream_chunk", content: "回复", created_at: "2026-05-01T00:00:02Z" },
                    { id: "m4", from_id: "ve-1", from_name: "Test VE", kind: "stream_end", created_at: "2026-05-01T00:00:03Z" },
                ],
            });

            renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(GroupDiscussionGetConsultationDetail).toHaveBeenCalledWith("test-session-1");
            expect(screen.getByText("之前的问题")).toBeTruthy();
            expect(screen.getByText("历史回复")).toBeTruthy();
        });

        it("keeps persisted answers that still start with the reasoning sentinel", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    { id: "history-answer", from_id: "ve-1", from_name: "Test VE", kind: "answer", content: "\x01visible answer", created_at: "2026-05-01T00:00:00Z" },
                ],
            });

            renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("visible answer")).toBeTruthy();
        });

        it("filters private reasoning markers while restoring saved messages", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    { id: "history-reasoning", from_id: "ve-1", from_name: "Test VE", kind: "stream_chunk", content: "\x01private reasoning", created_at: "2026-05-01T00:00:00Z" },
                    { id: "history-answer", from_id: "ve-1", from_name: "Test VE", kind: "stream_chunk", content: "visible\u0000 answer", created_at: "2026-05-01T00:00:01Z" },
                    { id: "history-end", from_id: "ve-1", from_name: "Test VE", kind: "stream_end", created_at: "2026-05-01T00:00:02Z" },
                ],
            });

            renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("visible answer")).toBeTruthy();
            expect(screen.queryByText("private reasoning")).toBeNull();
        });

        it("uses legacy chunk and Content fallbacks when primary content is empty", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    { id: "history-fallback", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "", Content: "legacy answer", created_at: "2026-05-01T00:00:00Z" },
                ],
            });

            renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("legacy answer")).toBeTruthy();
        });

        it("falls back to session messages when saved detail has no top-level messages", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: {
                    participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }],
                    messages: [],
                    Messages: [
                        { id: "session-m1", from_id: "human-1", from_name: "Me", kind: "statement", content: "session question", created_at: "2026-05-01T00:00:00Z" },
                        { id: "session-m2", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "session answer", created_at: "2026-05-01T00:00:01Z" },
                    ],
                },
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages.map((message) => message.role)).toEqual(["user", "assistant"]);
            expect(screen.getByText("session question")).toBeTruthy();
            expect(screen.getByText("session answer")).toBeTruthy();
        });

        it("restores attachments from saved digital employee history", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    {
                        id: "history-file-msg",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "statement",
                        content: "Saved file",
                        created_at: "2026-05-01T00:00:00Z",
                        file_attachments: [{ filename: "saved-report.pdf", file_url: "/api/ve/files/download/saved-report", size_bytes: 4096 }],
                    },
                    {
                        id: "history-image-msg",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "statement",
                        content: "Saved image",
                        created_at: "2026-05-01T00:00:01Z",
                        image_attachments: [{ filename: "saved-photo.png", file_url: "/api/ve/files/download/saved-photo", local_path: "D:\\cache\\saved-photo.png" }],
                    },
                ],
            });

            renderConversation({ existingSessionId: "test-session-1" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("Saved file")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-saved-report.pdf")).toBeTruthy();
            expect(screen.getByText("Saved image")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-saved-photo.png")).toBeTruthy();
            expect(GroupDiscussionAttachmentPreviewDataURL).toHaveBeenCalledWith("test-session-1", "D:\\cache\\saved-photo.png");
        });

        it("deduplicates overlapping saved history attachments", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ id: "ve-1", role_code: "speak" }] },
                messages: [
                    {
                        id: "history-duplicate-file",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "statement",
                        content: "duplicate file",
                        created_at: "2026-05-01T00:00:00Z",
                        attachments: [{ type: "file", filename: "duplicate.pdf", fileUrl: "/api/ve/files/download/duplicate", sizeBytes: 1024 }],
                        file_attachments: [{ filename: "duplicate.pdf", file_url: "/api/ve/files/download/duplicate", local_path: "D:\\cache\\duplicate.pdf", size_bytes: 1024 }],
                    },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("duplicate file")).toBeTruthy();
            expect(ref.current?.getState().messages[0]?.attachments).toHaveLength(1);
            expect(ref.current?.getState().messages[0]?.attachments?.[0]?.localPath).toBe("D:\\cache\\duplicate.pdf");
        });

        it("treats initiator-role history messages as local even without local relation", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speak" }] },
                messages: [
                    { id: "m-local", from_id: "human-1", from_name: "Me", kind: "statement", content: "local question", created_at: "2026-05-01T00:00:00Z" },
                    { id: "m-assistant", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "assistant answer", created_at: "2026-05-01T00:00:01Z" },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages.map((message) => message.role)).toEqual(["user", "assistant"]);
            expect(screen.getByText("local question")).toBeTruthy();
            expect(screen.getByText("assistant answer")).toBeTruthy();
        });

        it("treats generated initiator aliases as local in saved history", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ id: "machine-local", role_code: "initiator" }, { id: "machine-a", role_code: "speak" }] },
                messages: [
                    { id: "m-local", from_id: "ve-machine-local", from_name: "Me", kind: "statement", content: "local alias question", created_at: "2026-05-01T00:00:00Z" },
                    { id: "m-assistant", from_id: "ve_machine-a", from_name: "Test VE", kind: "statement", content: "assistant alias answer", created_at: "2026-05-01T00:00:01Z" },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="machine-a"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages.map((message) => message.role)).toEqual(["user", "assistant"]);
            expect(screen.getByText("local alias question")).toBeTruthy();
            expect(screen.getByText("assistant alias answer")).toBeTruthy();
        });

        it("merges saved stream chunks across generated VE aliases", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ id: "machine-a", role_code: "speak" }] },
                messages: [
                    { id: "m1", from_id: "ve-machine-a", from_name: "Test VE", kind: "stream_chunk", content: "alias ", created_at: "2026-05-01T00:00:00Z" },
                    { id: "m2", from_id: "machine-a", from_name: "Test VE", kind: "stream_end", content: "merged", created_at: "2026-05-01T00:00:01Z" },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="machine-a"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages).toHaveLength(1);
            expect(ref.current?.getState().messages[0]?.content).toBe("alias merged");
        });

        it("accepts camelCase fields in saved digital employee history", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ id: "human-1", roleCode: "initiator" }, { id: "ve-1", roleCode: "speak" }] },
                messages: [
                    { id: "camel-user", fromId: "human-1", fromName: "Me", kind: "statement", content: "camel question", createdAt: "2026-05-01T00:00:00Z" },
                    {
                        id: "camel-ve",
                        fromId: "ve-1",
                        fromName: "Test VE",
                        kind: "statement",
                        content: "camel answer",
                        createdAt: "2026-05-01T00:00:01Z",
                        fileAttachments: [{ filename: "camel-report.pdf", fileUrl: "/api/ve/files/download/camel-report", sizeBytes: 2048 }],
                    },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages.map((message) => message.role)).toEqual(["user", "assistant"]);
            expect(screen.getByText("camel question")).toBeTruthy();
            expect(screen.getByText("camel answer")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-camel-report.pdf")).toBeTruthy();
        });

        it("accepts PascalCase fields in saved digital employee history", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ ID: "human-1", RoleCode: "initiator" }, { ID: "ve-1", RoleCode: "speak" }] },
                messages: [
                    { ID: "pascal-user", FromID: "human-1", FromName: "Me", Kind: "statement", Content: "pascal question", CreatedAt: "2026-05-01T00:00:00Z" },
                    {
                        ID: "pascal-ve",
                        FromID: "ve-1",
                        FromName: "Test VE",
                        Kind: "stream_chunk",
                        Content: "pascal",
                        CreatedAt: "2026-05-01T00:00:01Z",
                    },
                    {
                        ID: "pascal-end",
                        FromID: "ve-1",
                        Kind: "stream_end",
                        Content: " answer",
                        Attachments: [{ Filename: "pascal-generic.txt", FileURL: "/api/ve/files/download/pascal-generic", SizeBytes: "512", MimeType: "text/plain" }],
                        FileAttachments: [{ Filename: "pascal-report.pdf", FileURL: "/api/ve/files/download/pascal-report", SizeBytes: "2048" }],
                    },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages.map((message) => message.role)).toEqual(["user", "assistant"]);
            expect(screen.getByText("pascal question")).toBeTruthy();
            expect(screen.getByText("pascal answer")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-pascal-generic.txt")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-pascal-report.pdf")).toBeTruthy();
            expect(ref.current?.getState().messages[1]?.attachments?.map((attachment) => attachment.sizeBytes)).toEqual([512, 2048]);
        });

        it("ignores malformed history attachment lists and parses string sizes", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1" },
                session: { participants: [{ id: "ve-1", role_code: "speak" }] },
                messages: [
                    {
                        id: "history-size-string",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "statement",
                        content: "sized attachment",
                        created_at: "2026-05-01T00:00:00Z",
                        imageAttachments: { malformed: true },
                        file_attachments: [{ filename: "string-size.pdf", file_url: "/api/ve/files/download/string-size", size_bytes: "4096" }],
                    },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("sized attachment")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-string-size.pdf")).toBeTruthy();
            expect(ref.current?.getState().messages[0]?.attachments?.[0]?.sizeBytes).toBe(4096);
        });

        it("merges stream_end attachment enrichment while restoring history", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speak" }] },
                messages: [
                    {
                        id: "history-stream-file",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "stream_chunk",
                        content: "final file",
                        created_at: "2026-05-01T00:00:00Z",
                        file_attachments: [{ filename: "final-report.pdf", file_url: "/api/ve/files/download/final-report", size_bytes: 4096 }],
                    },
                    {
                        id: "history-stream-end",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "stream_end",
                        created_at: "2026-05-01T00:00:01Z",
                        file_attachments: [{ filename: "final-report.pdf", file_url: "/api/ve/files/download/final-report", local_path: "D:\\cache\\final-report.pdf", size_bytes: 4096 }],
                    },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(screen.getByText("final file")).toBeTruthy();
            expect(screen.getByTestId("ve-att-chip-final-report.pdf")).toBeTruthy();
            expect(ref.current?.getState().messages).toHaveLength(1);
            expect(ref.current?.getState().messages[0]?.attachments?.[0]?.localPath).toBe("D:\\cache\\final-report.pdf");
        });

        it("keeps attachment-only stream_end history messages without prior chunks", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speak" }] },
                messages: [
                    {
                        id: "history-end-only",
                        from_id: "ve-1",
                        from_name: "Test VE",
                        kind: "stream_end",
                        created_at: "2026-05-01T00:00:00Z",
                        file_attachments: [{ filename: "end-only.pdf", file_url: "/api/ve/files/download/end-only", local_path: "D:\\cache\\end-only.pdf" }],
                    },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages).toHaveLength(1);
            expect(screen.getByTestId("ve-att-chip-end-only.pdf")).toBeTruthy();
            expect(ref.current?.getState().messages[0]?.attachments?.[0]?.localPath).toBe("D:\\cache\\end-only.pdf");
        });

        it("merges stream_end content into the active restored stream", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speak" }] },
                messages: [
                    { id: "history-stream-start", from_id: "ve-1", from_name: "Test VE", kind: "stream_chunk", content: "Hello", created_at: "2026-05-01T00:00:00Z" },
                    { id: "history-stream-final", from_id: "ve-1", from_name: "Test VE", kind: "stream_end", content: " world", created_at: "2026-05-01T00:00:01Z" },
                ],
            });

            const ref = createRef<VEConversationHandle>();
            render(
                <VEConversationView
                    ref={ref}
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn()}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={vi.fn()}
                />
            );
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(ref.current?.getState().messages).toHaveLength(1);
            expect(screen.getByText("Hello world")).toBeTruthy();
        });

        it("shows the local intro instead of loading remote history when opening a fresh VE tab", async () => {
            const initiate = vi.fn().mockResolvedValue({ session_id: "reused-session-1", ve_id: "ve-1", ve_name: "Test VE" });
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "reused-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    { id: "m-reused-1", from_id: "human-1", from_name: "Me", kind: "statement", content: "earlier question", created_at: "2026-05-01T00:00:00Z" },
                    { id: "m-reused-2", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "earlier answer", created_at: "2026-05-01T00:00:01Z" },
                ],
            });

            renderConversation({ initiateConversation: initiate });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(initiate).toHaveBeenCalledWith("ve-1");
            expect(GroupDiscussionGetConsultationDetail).not.toHaveBeenCalled();
            expect(screen.getByTestId("ve-local-intro-badge-local-intro:ve_1")).toBeTruthy();
        });

        it("shows the local intro when opening a fresh VE tab even if sticky session exists remotely", async () => {
            const initiate = vi.fn().mockResolvedValue({ session_id: "reused-session-1", ve_id: "ve-1", ve_name: "Test VE" });
            (GroupDiscussionGetConsultationDetail as any).mockRejectedValueOnce(new Error("history lookup failed"));

            renderConversation({ initiateConversation: initiate, lang: "en", veSkillDescription: "contract review" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(GroupDiscussionGetConsultationDetail).not.toHaveBeenCalled();
            expect(screen.getByText("Hi, I am Test VE.")).toBeTruthy();
            expect(screen.getByTestId("ve-local-intro-badge-local-intro:ve_1").textContent).toBe("Local intro");
        });

        it("still loads remote history for explicitly resumed existing VE sessions", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "reused-session-1", local_relation: "initiated_by_me" },
                session: { participants: [{ id: "human-1", role_code: "initiator" }, { id: "ve-1", role_code: "speaker" }] },
                messages: [
                    { id: "m-reused-1", from_id: "human-1", from_name: "Me", kind: "statement", content: "saved question", created_at: "2026-05-01T00:00:00Z" },
                    { id: "m-reused-2", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "saved answer", created_at: "2026-05-01T00:00:01Z" },
                ],
            });

            renderConversation({ existingSessionId: "reused-session-1", lang: "en", veSkillDescription: "contract review" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(GroupDiscussionGetConsultationDetail).toHaveBeenCalledWith("reused-session-1");
            expect(screen.getByText("saved question")).toBeTruthy();
            expect(screen.getByText("saved answer")).toBeTruthy();
            expect(screen.queryByText("Hi, I am Test VE.")).toBeNull();
        });

        it("does not show the local intro when an explicitly resumed existing VE session cannot load history", async () => {
            const initiate = vi.fn().mockResolvedValue({ session_id: "reused-session-1", ve_id: "ve-1", ve_name: "Test VE" });
            (GroupDiscussionGetConsultationDetail as any).mockRejectedValueOnce(new Error("hub returned 404: consultation not found"));

            renderConversation({ existingSessionId: "reused-session-1", initiateConversation: initiate, lang: "en", veSkillDescription: "contract review" });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(GroupDiscussionGetConsultationDetail).toHaveBeenCalledWith("reused-session-1");
            expect(screen.queryByText("Hi, I am Test VE.")).toBeNull();
            expect(screen.queryByTestId("ve-local-intro-badge-local-intro:ve_1")).toBeNull();
        });

        it("does not replace already provided messages with fetched history", async () => {
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValueOnce({
                discussion: { id: "test-session-1", local_relation: "initiated_by_me" },
                messages: [
                    { id: "history-msg", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "history answer", created_at: "2026-05-01T00:00:00Z" },
                ],
            });

            renderConversation({
                existingSessionId: "test-session-1",
                initialMessages: [{ id: "current-msg", role: "assistant", content: "current answer", timestamp: 1 }],
            });
            await act(async () => { await vi.runAllTimersAsync(); });

            expect(GroupDiscussionGetConsultationDetail).not.toHaveBeenCalled();
            expect(screen.getByText("current answer")).toBeTruthy();
            expect(screen.queryByText("history answer")).toBeNull();
        });

        it("clears VE history with an explicit /clear command", async () => {
            const close = vi.fn().mockResolvedValue(undefined);
            const onConversationCleared = vi.fn();
            renderConversation({
                existingSessionId: "test-session-1",
                closeSession: close,
                onConversationCleared,
                initialMessages: [{ id: "old-msg", role: "assistant", content: "old answer", timestamp: 1 }],
            });

            expect(screen.getByText("old answer")).toBeTruthy();
            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "/clear" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.queryByText("old answer")).toBeNull();
            expect(textarea.value).toBe("");
            expect(close).toHaveBeenCalledWith("test-session-1");
            expect(onConversationCleared).toHaveBeenCalledTimes(1);
        });

        it("starts a fresh group session with all remote participants after clear", async () => {
            const initiateGroupConversation = vi.fn().mockResolvedValue({ session_id: "group-session-2", ve_id: "ve-1,ve-2", ve_name: "Group" });
            const registerLocalExecutorInGroup = vi.fn().mockResolvedValue({ participant_id: "machine-local", display_name: "Local" });
            const close = vi.fn().mockResolvedValue(undefined);
            const { rerender } = renderConversation({
                existingSessionId: "group-session-1",
                closeSession: close,
                initiateGroupConversation,
                registerLocalExecutorInGroup,
                participants: [
                    { id: "ve-1", name: "Agent A", online: true },
                    { id: "ve-2", name: "Agent B", online: true },
                    { id: "machine-local", name: "Local", online: true },
                ],
                initialMessages: [{ id: "old-msg", role: "assistant", content: "old answer", timestamp: 1 }],
                clearSignal: 0,
            });

            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Agent A"
                    theme={mockTheme}
                    lang="en"
                    existingSessionId="group-session-1"
                    initiateConversation={vi.fn()}
                    initiateGroupConversation={initiateGroupConversation}
                    registerLocalExecutorInGroup={registerLocalExecutorInGroup}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={close}
                    participants={[
                        { id: "ve-1", name: "Agent A", online: true },
                        { id: "ve-2", name: "Agent B", online: true },
                        { id: "machine-local", name: "Local", online: true },
                    ]}
                    clearSignal={1}
                />
            );

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(close).toHaveBeenCalledWith("group-session-1");
            expect(initiateGroupConversation).toHaveBeenCalledWith(["ve-1", "ve-2"]);
            expect(registerLocalExecutorInGroup).toHaveBeenCalledWith("group-session-2");
        });

        it("does not duplicate primary participant across ve aliases when clearing group history", async () => {
            const initiateGroupConversation = vi.fn().mockResolvedValue({ session_id: "group-session-2", ve_id: "ve-machine-1,machine-2", ve_name: "Group" });
            const close = vi.fn().mockResolvedValue(undefined);
            renderConversation({
                veId: "ve-machine-1",
                existingSessionId: "group-session-1",
                closeSession: close,
                initiateGroupConversation,
                participants: [
                    { id: "machine-1", name: "Agent A", online: true },
                    { id: "machine-2", name: "Agent B", online: true },
                ],
                initialMessages: [{ id: "old-msg", role: "assistant", content: "old answer", timestamp: 1 }],
            });

            const textarea = screen.getByTestId("ve-input-textarea") as HTMLTextAreaElement;
            fireEvent.change(textarea, { target: { value: "/clear" } });
            fireEvent.keyDown(textarea, { key: "Enter" });

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(initiateGroupConversation).toHaveBeenCalledWith(["ve-machine-1", "machine-2"]);
        });

        it("clears VE history when the tab manager sends a clear signal", async () => {
            const close = vi.fn().mockResolvedValue(undefined);
            const { rerender } = renderConversation({
                existingSessionId: "test-session-1",
                closeSession: close,
                initialMessages: [{ id: "old-msg", role: "assistant", content: "old answer", timestamp: 1 }],
                clearSignal: 0,
            });

            expect(screen.getByText("old answer")).toBeTruthy();
            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    existingSessionId="test-session-1"
                    initiateConversation={vi.fn().mockResolvedValue({ session_id: "test-session-2", ve_id: "ve-1", ve_name: "Test VE" })}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={close}
                    clearSignal={1}
                />
            );

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.queryByText("old answer")).toBeNull();
            expect(close).toHaveBeenCalledWith("test-session-1");
        });

        it("shows the local intro again after local VE history is cleared and a fresh session starts", async () => {
            const close = vi.fn().mockResolvedValue(undefined);
            (GroupDiscussionGetConsultationDetail as any).mockResolvedValue({
                discussion: { id: "test-session-2", local_relation: "initiated_by_me" },
                messages: [
                    { id: "history-msg", from_id: "ve-1", from_name: "Test VE", kind: "statement", content: "remote old answer", created_at: "2026-05-01T00:00:00Z" },
                ],
            });
            const { rerender } = renderConversation({
                existingSessionId: "test-session-1",
                closeSession: close,
                initialMessages: [{ id: "old-msg", role: "assistant", content: "old answer", timestamp: 1 }],
                clearSignal: 0,
                lang: "en",
                veSkillDescription: "contract review",
            });

            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="en"
                    existingSessionId="test-session-1"
                    veSkillDescription="contract review"
                    initiateConversation={vi.fn().mockResolvedValue({ session_id: "test-session-2", ve_id: "ve-1", ve_name: "Test VE" })}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    closeSession={close}
                    clearSignal={1}
                />
            );

            await act(async () => { await vi.runAllTimersAsync(); });
            expect(screen.queryByText("old answer")).toBeNull();
            expect(screen.queryByText("remote old answer")).toBeNull();
            expect(GroupDiscussionGetConsultationDetail).not.toHaveBeenCalled();
            expect(screen.getByTestId("ve-local-intro-badge-local-intro:ve_1").textContent).toBe("Local intro");
            expect(screen.getByText("Hi, I am Test VE.")).toBeTruthy();
        });

        it("ignores stale session creation result after clear starts a fresh session", async () => {
            let resolveOld!: (value: { session_id: string; ve_id: string; ve_name: string }) => void;
            let resolveFresh!: (value: { session_id: string; ve_id: string; ve_name: string }) => void;
            const oldSession = new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveOld = resolve; });
            const freshSession = new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveFresh = resolve; });
            const initiate = vi.fn()
                .mockReturnValueOnce(oldSession)
                .mockReturnValueOnce(freshSession);
            const onSessionIdChange = vi.fn();
            const { rerender } = renderConversation({ initiateConversation: initiate, onSessionIdChange, clearSignal: 0 });
            await act(async () => { await Promise.resolve(); });
            expect(initiate).toHaveBeenCalledTimes(1);

            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Test VE"
                    theme={mockTheme}
                    lang="zh"
                    initiateConversation={initiate}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    onSessionIdChange={onSessionIdChange}
                    clearSignal={1}
                />
            );
            await act(async () => { await Promise.resolve(); });
            expect(initiate).toHaveBeenCalledTimes(2);

            resolveOld({ session_id: "stale-session", ve_id: "ve-1", ve_name: "Test VE" });
            await act(async () => { await Promise.resolve(); });
            expect(onSessionIdChange).not.toHaveBeenCalledWith("stale-session");

            resolveFresh({ session_id: "fresh-session", ve_id: "ve-1", ve_name: "Test VE" });
            await act(async () => { await Promise.resolve(); });
            expect(onSessionIdChange).toHaveBeenCalledWith("fresh-session");
            expect(onSessionIdChange).not.toHaveBeenCalledWith("stale-session");
        });

        it("does not register the local executor into a stale group session after clear", async () => {
            let resolveOld!: (value: { session_id: string; ve_id: string; ve_name: string }) => void;
            let resolveFresh!: (value: { session_id: string; ve_id: string; ve_name: string }) => void;
            const oldSession = new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveOld = resolve; });
            const freshSession = new Promise<{ session_id: string; ve_id: string; ve_name: string }>((resolve) => { resolveFresh = resolve; });
            const initiateGroupConversation = vi.fn()
                .mockReturnValueOnce(oldSession)
                .mockReturnValueOnce(freshSession);
            const registerLocalExecutorInGroup = vi.fn().mockResolvedValue({ participant_id: "machine-local" });
            const participants = [
                { id: "ve-1", name: "Agent A", online: true },
                { id: "machine-local", name: "Local", online: true },
            ];
            const { rerender } = renderConversation({
                participants,
                initiateGroupConversation,
                registerLocalExecutorInGroup,
                clearSignal: 0,
            });
            await act(async () => { await Promise.resolve(); });

            rerender(
                <VEConversationView
                    veId="ve-1"
                    veName="Agent A"
                    theme={mockTheme}
                    lang="en"
                    initiateGroupConversation={initiateGroupConversation}
                    registerLocalExecutorInGroup={registerLocalExecutorInGroup}
                    sendMessage={vi.fn()}
                    sendMessageWithAttachments={vi.fn()}
                    participants={participants}
                    clearSignal={1}
                />
            );
            await act(async () => { await Promise.resolve(); });

            resolveOld({ session_id: "stale-group-session", ve_id: "ve-1", ve_name: "Group" });
            await act(async () => { await Promise.resolve(); });
            expect(registerLocalExecutorInGroup).not.toHaveBeenCalledWith("stale-group-session");

            resolveFresh({ session_id: "fresh-group-session", ve_id: "ve-1", ve_name: "Group" });
            await act(async () => { await Promise.resolve(); });
            expect(registerLocalExecutorInGroup).toHaveBeenCalledWith("fresh-group-session");
            expect(registerLocalExecutorInGroup).not.toHaveBeenCalledWith("stale-group-session");
        });
    });
});

describe("VEConversationView thinking process", () => {
    it("renders a settled thought as prose, not one run-on line", () => {
        renderConversation({
            initialMessages: [
                {
                    id: "ve-thought-1",
                    role: "assistant",
                    content: "查完了。",
                    timestamp: 2,
                    reasoning: "先确认入口文件的位置。\n\n再决定改动范围。",
                },
            ],
        });
        const body = screen.getByTestId("assistant-reasoning-body");
        const leaves = Array.from(body.querySelectorAll("div")).filter(node => node.children.length === 0);
        // The paragraph break survives: two thoughts are two blocks.
        expect(leaves.length).toBe(2);
        expect(leaves[0].textContent).toContain("先确认入口文件的位置。");
        expect(leaves[1].textContent).toContain("再决定改动范围。");
    });
});

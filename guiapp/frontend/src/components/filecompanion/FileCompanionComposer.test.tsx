// @vitest-environment jsdom
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCompanionUiLang } from "../../i18n/mnCompanion";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { FileCompanionComposer } from "./FileCompanionComposer";
import { fileCompanionInputHistory, hydrateFileCompanionInputHistory, rememberFileCompanionInput } from "./fileCompanionInputHistory";

const ASSISTANT_PROMPT_HISTORY_KEY = "ai-assistant-prompt-history";

function Harness({ path = "a.pdf", busy = false, onQueue }: { path?: string; busy?: boolean; onQueue?: (text: string) => boolean }) {
    const [value, setValue] = useState("");
    const [sent, setSent] = useState<string[]>([]);
    const [queued, setQueued] = useState<string[]>([]);
    return (
        <>
            <FileCompanionComposer
                path={path}
                value={value}
                busy={busy}
                onChange={setValue}
                onSubmit={() => {
                    setSent((prev) => [...prev, value.trim()]);
                    setValue("");
                }}
                onQueue={onQueue ? (text) => {
                    setQueued((prev) => [...prev, text]);
                    return onQueue(text);
                } : undefined}
            />
            <div data-testid="sent">{sent.join("|")}</div>
            <div data-testid="queued">{queued.join("|")}</div>
        </>
    );
}

function input(): HTMLTextAreaElement {
    return screen.getByTestId("file-companion-input") as HTMLTextAreaElement;
}

beforeEach(() => {
    hydrateFileCompanionInputHistory([]);
});

afterEach(() => {
    setCompanionUiLang("zh-Hans");
});

describe("FileCompanionComposer", () => {
    it("shows the Khalkha send button when lang is mn", () => {
        render(<FileCompanionComposer path="a.pdf" value="" lang="mn" onChange={() => undefined} onSubmit={() => undefined} />);
        const send = screen.getByTestId("file-companion-send");
        expect(send.textContent).toBe("Илгээх");
        expect(send.textContent).not.toMatch(/[\u3400-\u9fff]/);
    });

    it("walks sent questions with the arrow keys and restores the draft on Escape", async () => {
        render(<Harness />);
        fireEvent.change(input(), { target: { value: "文件里有什么" } });
        fireEvent.click(screen.getByTestId("file-companion-send"));
        fireEvent.change(input(), { target: { value: "再总结一下" } });
        fireEvent.click(screen.getByTestId("file-companion-send"));
        expect(screen.getByTestId("sent").textContent).toBe("文件里有什么|再总结一下");

        fireEvent.change(input(), { target: { value: "草稿" } });
        input().setSelectionRange(2, 2);
        fireEvent.keyDown(input(), { key: "ArrowUp" });
        await waitFor(() => expect(input().value).toBe("再总结一下"));
        input().setSelectionRange(input().value.length, input().value.length);
        fireEvent.keyDown(input(), { key: "ArrowUp" });
        await waitFor(() => expect(input().value).toBe("文件里有什么"));
        fireEvent.keyDown(input(), { key: "Escape" });
        await waitFor(() => expect(input().value).toBe("草稿"));
    });

    it("completes a prefix without sending", async () => {
        render(<Harness />);
        fireEvent.change(input(), { target: { value: "文件里有什么" } });
        fireEvent.click(screen.getByTestId("file-companion-send"));
        fireEvent.change(input(), { target: { value: "文件里" } });
        const list = await screen.findByTestId("file-companion-input-history");
        expect(list.textContent).toContain("文件里有什么");
        fireEvent.keyDown(input(), { key: "Enter" });
        await waitFor(() => expect(input().value).toBe("文件里有什么"));
        expect(screen.getByTestId("sent").textContent).toBe("文件里有什么");
        expect(screen.queryByTestId("file-companion-input-history")).toBeNull();
    });

    it("ignores the assistant prompt history", async () => {
        localStorage.setItem(ASSISTANT_PROMPT_HISTORY_KEY, JSON.stringify(["助手里的一句"]));
        rememberFileCompanionInput("文件里有什么");
        render(<Harness />);
        input().setSelectionRange(0, 0);
        fireEvent.keyDown(input(), { key: "ArrowUp" });
        await waitFor(() => expect(input().value).toBe("文件里有什么"));
        fireEvent.change(input(), { target: { value: "助手" } });
        expect(screen.queryByTestId("file-companion-input-history")).toBeNull();
        expect(JSON.parse(localStorage.getItem(ASSISTANT_PROMPT_HISTORY_KEY) || "[]")).toEqual(["助手里的一句"]);
        expect(fileCompanionInputHistory()).toContain("文件里有什么");
    });

    it("puts the draft back on the file being left", async () => {
        rememberFileCompanionInput("旧问题");
        function TwoFiles() {
            const [file, setFile] = useState("a.pdf");
            const [drafts, setDrafts] = useState<Record<string, string>>({ "a.pdf": "", "b.pdf": "" });
            return (
                <>
                    <FileCompanionComposer
                        path={file}
                        value={drafts[file] ?? ""}
                        onChange={(next) => setDrafts((current) => ({ ...current, [file]: next }))}
                        onSubmit={() => undefined}
                    />
                    <button type="button" data-testid="switch-file" onClick={() => setFile("b.pdf")}>switch</button>
                    <div data-testid="draft-a">{drafts["a.pdf"]}</div>
                    <div data-testid="draft-b">{drafts["b.pdf"]}</div>
                </>
            );
        }
        render(<TwoFiles />);
        fireEvent.change(input(), { target: { value: "草稿" } });
        input().setSelectionRange(2, 2);
        fireEvent.keyDown(input(), { key: "ArrowUp" });
        await waitFor(() => expect(input().value).toBe("旧问题"));
        fireEvent.click(screen.getByTestId("switch-file"));
        await waitFor(() => expect(screen.getByTestId("draft-a").textContent).toBe("草稿"));
        expect(input().value).toBe("");
        expect(screen.getByTestId("draft-b").textContent).toBe("");
    });

    it("keeps another file's history walk when a late accept lands", async () => {
        rememberFileCompanionInput("旧问题");
        let resolveSend: (value: boolean) => void = () => {};
        function TwoFiles() {
            const [file, setFile] = useState("a.pdf");
            const [drafts, setDrafts] = useState<Record<string, string>>({ "a.pdf": "请改写", "b.pdf": "" });
            return (
                <>
                    <FileCompanionComposer
                        path={file}
                        value={drafts[file] ?? ""}
                        onChange={(next) => setDrafts((current) => ({ ...current, [file]: next }))}
                        onSubmit={() => new Promise<boolean>((resolve) => { resolveSend = resolve; })}
                    />
                    <button type="button" data-testid="switch-file" onClick={() => setFile("b.pdf")}>switch</button>
                    <div data-testid="draft-b">{drafts["b.pdf"]}</div>
                </>
            );
        }
        render(<TwoFiles />);
        fireEvent.click(screen.getByTestId("file-companion-send"));
        fireEvent.click(screen.getByTestId("switch-file"));
        input().setSelectionRange(0, 0);
        fireEvent.keyDown(input(), { key: "ArrowUp" });
        await waitFor(() => expect(input().value).toBe("旧问题"));
        await act(async () => { resolveSend(true); });
        await waitFor(() => expect(fileCompanionInputHistory()).toContain("请改写"));
        fireEvent.keyDown(input(), { key: "Escape" });
        await waitFor(() => expect(input().value).toBe(""));
        expect(screen.getByTestId("draft-b").textContent).toBe("");
    });

    it("does not store a question the host refuses", async () => {
        function Refusing() {
            const [value, setValue] = useState("请改写");
            return (
                <FileCompanionComposer
                    path="a.pdf"
                    value={value}
                    onChange={setValue}
                    onSubmit={async () => false}
                />
            );
        }
        render(<Refusing />);
        fireEvent.click(screen.getByTestId("file-companion-send"));
        await act(async () => {
            await Promise.resolve();
            await Promise.resolve();
        });
        expect(input().value).toBe("请改写");
        expect(fileCompanionInputHistory()).toEqual([]);
    });

    it("does not store a question while a turn is in flight", () => {
        render(<Harness busy />);
        expect(screen.getByTestId("file-companion-send").textContent).toBe("处理中");
        fireEvent.change(input(), { target: { value: "先别发出去" } });
        fireEvent.keyDown(input(), { key: "Enter" });
        fireEvent.click(screen.getByTestId("file-companion-send"));
        expect(screen.getByTestId("sent").textContent).toBe("");
        expect(input().value).toBe("先别发出去");
        expect(fileCompanionInputHistory()).toEqual([]);
    });

    it("queues a question typed while a turn is in flight", async () => {
        render(<Harness busy onQueue={() => true} />);
        fireEvent.change(input(), { target: { value: "接着问" } });
        fireEvent.keyDown(input(), { key: "Enter" });
        await waitFor(() => expect(screen.getByTestId("queued").textContent).toBe("接着问"));
        // The line waits for the next turn. It is not a turn of its own.
        expect(screen.getByTestId("sent").textContent).toBe("");
        await waitFor(() => expect(input().value).toBe(""));
        expect(fileCompanionInputHistory()).toContain("接着问");
    });

    it("queues a question from the queue button and keeps a refused line in the box", async () => {
        render(<Harness busy onQueue={() => true} />);
        const queue = screen.getByTestId("file-companion-queue-send");
        expect(queue.textContent).toBe("排队");
        fireEvent.change(input(), { target: { value: "排队的问题" } });
        fireEvent.click(queue);
        await waitFor(() => expect(screen.getByTestId("queued").textContent).toBe("排队的问题"));
        await waitFor(() => expect(input().value).toBe(""));

        render(<Harness busy onQueue={() => false} />);
        fireEvent.change(screen.getAllByTestId("file-companion-input")[1], { target: { value: "被拒绝" } });
        fireEvent.click(screen.getAllByTestId("file-companion-queue-send")[1]);
        expect((screen.getAllByTestId("file-companion-input")[1] as HTMLTextAreaElement).value).toBe("被拒绝");
    });

    it("runs a reset command instead of queueing it", () => {
        const onSubmit = vi.fn();
        const onQueue = vi.fn();
        render(
            <FileCompanionComposer
                path="a.pdf"
                value="/clear"
                busy
                onChange={() => undefined}
                onSubmit={onSubmit}
                onQueue={onQueue}
            />,
        );
        fireEvent.click(screen.getByTestId("file-companion-queue-send"));
        expect(onSubmit).toHaveBeenCalledTimes(1);
        expect(onQueue).not.toHaveBeenCalled();
    });

    it("says the running turn takes the next line", () => {
        render(<Harness busy onQueue={() => true} />);
        expect(input().getAttribute("placeholder")).toBe("任务运行中，输入后回车将排队");
        render(<Harness />);
        expect(screen.getAllByTestId("file-companion-input")[1].getAttribute("placeholder")).toBe("输入问题，Enter 发送");
    });

    it("cancels a running turn from the progress button and leaves the draft", () => {
        const onSubmit = vi.fn();
        const onCancel = vi.fn();
        render(
            <FileCompanionComposer
                path="a.pdf"
                value="方法的实验充分吗?"
                busy
                onChange={() => undefined}
                onSubmit={onSubmit}
                onCancel={onCancel}
            />,
        );
        const button = screen.getByTestId("file-companion-send");
        expect(button.textContent).toBe("处理中");
        expect(button.getAttribute("type")).toBe("button");
        expect(button.getAttribute("aria-label")).toBe("取消");
        expect((button as HTMLButtonElement).disabled).toBe(false);
        fireEvent.click(button);
        expect(onCancel).toHaveBeenCalledTimes(1);
        expect(onSubmit).not.toHaveBeenCalled();
        expect(input().value).toBe("方法的实验充分吗?");
        expect(fileCompanionInputHistory()).toEqual([]);
    });

    it("sends when the button is idle", () => {
        render(<Harness />);
        fireEvent.change(input(), { target: { value: "方法的实验充分吗" } });
        const button = screen.getByTestId("file-companion-send");
        expect(button.textContent).toBe("发送");
        expect(button.getAttribute("type")).toBe("submit");
        expect(button.getAttribute("aria-label")).toBe("发送");
        fireEvent.click(button);
        expect(screen.getByTestId("sent").textContent).toBe("方法的实验充分吗");
        expect(fileCompanionInputHistory()).toContain("方法的实验充分吗");
    });
});

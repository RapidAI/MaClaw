// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { act, renderHook } from "@testing-library/react";
import {
    _resetCompanionInputQueueCounter,
    companionQueuedInputPreview,
    companionQueuedInputsFor,
    enqueueCompanionInput,
    removeCompanionQueuedInput,
    restoreCompanionQueuedInput,
    takeCompanionQueuedInput,
    useCompanionInputQueue,
    type CompanionQueuedInput,
} from "./companionInputQueue";

beforeEach(() => {
    _resetCompanionInputQueueCounter();
});

afterEach(() => {
    _resetCompanionInputQueueCounter();
});

describe("companion pre-input queue", () => {
    it("keeps the lines of each file apart", () => {
        let queue: CompanionQueuedInput[] = [];
        queue = enqueueCompanionInput(queue, "a.pdf", "第一个问题").queue;
        queue = enqueueCompanionInput(queue, "b.pdf", "另一个文件").queue;
        queue = enqueueCompanionInput(queue, "a.pdf", "第二个问题").queue;
        expect(companionQueuedInputsFor(queue, "a.pdf").map((entry) => entry.text)).toEqual(["第一个问题", "第二个问题"]);
        expect(companionQueuedInputsFor(queue, "b.pdf").map((entry) => entry.text)).toEqual(["另一个文件"]);
    });

    it("refuses a blank line and a missing file", () => {
        const result = enqueueCompanionInput([], "a.pdf", "   ");
        expect(result.entry).toBeNull();
        expect(result.queue).toEqual([]);
        const noPath = enqueueCompanionInput([], "", "问题");
        expect(noPath.entry).toBeNull();
    });

    it("takes the oldest line of a file and puts a refused one back at the head", () => {
        let queue: CompanionQueuedInput[] = [];
        queue = enqueueCompanionInput(queue, "a.pdf", "第一个").queue;
        queue = enqueueCompanionInput(queue, "a.pdf", "第二个").queue;
        const taken = takeCompanionQueuedInput(queue, "a.pdf");
        expect(taken.entry?.text).toBe("第一个");
        expect(companionQueuedInputsFor(taken.queue, "a.pdf")).toHaveLength(1);
        const restored = restoreCompanionQueuedInput(taken.queue, taken.entry!);
        expect(companionQueuedInputsFor(restored, "a.pdf").map((entry) => entry.text)).toEqual(["第一个", "第二个"]);
        expect(takeCompanionQueuedInput(queue, "c.pdf").entry).toBeNull();
    });

    it("keeps the passage the line was written about", () => {
        const result = enqueueCompanionInput([], "a.pdf", "这一段讲了什么", { selection: "选中的原文", selectionStart: 12 });
        expect(result.entry?.selection).toBe("选中的原文");
        expect(result.entry?.selectionStart).toBe(12);
        // A line without a passage carries none.
        const plain = enqueueCompanionInput([], "a.pdf", "没有问题");
        expect(plain.entry?.selection).toBeUndefined();
    });

    it("removes one line and leaves the others", () => {
        let queue: CompanionQueuedInput[] = [];
        queue = enqueueCompanionInput(queue, "a.pdf", "第一个").queue;
        queue = enqueueCompanionInput(queue, "a.pdf", "第二个").queue;
        const id = queue[0].id;
        const removed = removeCompanionQueuedInput(queue, id);
        expect(removed.removed?.text).toBe("第一个");
        expect(removed.queue).toHaveLength(1);
        expect(removeCompanionQueuedInput(removed.queue, "nope").removed).toBeNull();
    });

    it("previews a long line without cutting the words apart", () => {
        expect(companionQueuedInputPreview("短问题")).toBe("短问题");
        const long = "问".repeat(120);
        expect(companionQueuedInputPreview(long)).toHaveLength(81);
    });

    it("queues, takes and restores through the hook", () => {
        const { result } = renderHook(() => useCompanionInputQueue());
        act(() => {
            result.current.enqueue("a.pdf", "第一个问题");
        });
        act(() => {
            result.current.enqueue("a.pdf", "第二个问题");
        });
        expect(result.current.forPath("a.pdf")).toHaveLength(2);
        const holder: { entry: CompanionQueuedInput | null } = { entry: null };
        act(() => {
            holder.entry = result.current.takeHead("a.pdf");
        });
        expect(holder.entry?.text).toBe("第一个问题");
        expect(result.current.forPath("a.pdf")).toHaveLength(1);
        act(() => {
            if (holder.entry) result.current.restoreHead(holder.entry);
        });
        expect(result.current.forPath("a.pdf").map((entry) => entry.text)).toEqual(["第一个问题", "第二个问题"]);
        act(() => {
            expect(result.current.remove(result.current.forPath("a.pdf")[0].id)).toBe(true);
        });
        expect(result.current.forPath("a.pdf")).toHaveLength(1);
    });
});

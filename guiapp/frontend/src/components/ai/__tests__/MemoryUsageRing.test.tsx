import React from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryUsageRing } from "../MemoryUsageRing";

const { getMemoryStatus, listeners } = vi.hoisted(() => ({
    getMemoryStatus: vi.fn(),
    listeners: new Map<string, Set<() => void>>(),
}));

vi.mock("../../../utils/wailsAppModule", () => ({
    getWailsAppModule: vi.fn(async () => ({ GetMemoryStatus: getMemoryStatus })),
}));

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: vi.fn((name: string, handler: () => void) => {
        if (!listeners.has(name)) listeners.set(name, new Set());
        listeners.get(name)!.add(handler);
        return () => { listeners.get(name)?.delete(handler); };
    }),
}));

const theme = { textMuted: "#777" } as any;

const statusFixture = {
    total_entries: 232,
    max_capacity: 2000,
    capacity_percent: 11.6,
    recallable_entries: 218,
    task_management_entries: 6,
    dormant_entries: 8,
    superseded_entries: 4,
    invalid_entries: 2,
    archived_entries: 0,
    stale_entries: 12,
    pinned_entries: 3,
    embedder_active: true,
    oldest_entry: "2025-11-02T09:00:00Z",
    newest_entry: "2025-12-09T09:45:00Z",
    categories: [
        { category: "user_fact", count: 96, percent: 41.4 },
        { category: "project_knowledge", count: 58, percent: 25.0 },
        { category: "preference", count: 31, percent: 13.4 },
        { category: "self_identity", count: 21, percent: 9.1 },
        { category: "instruction", count: 12, percent: 5.2 },
        { category: "unknown_cat", count: 8, percent: 3.4 },
        { category: "task_artifact", count: 4, percent: 1.7 },
        { category: "session_checkpoint", count: 2, percent: 0.9 },
    ],
};

async function renderRing() {
    render(<MemoryUsageRing theme={theme} themeMode="light" lang="zh-Hans" size={20} />);
    return await screen.findByTestId("memory-usage-ring");
}

describe("MemoryUsageRing composition card", () => {
    beforeEach(() => {
        getMemoryStatus.mockReset();
        listeners.clear();
        getMemoryStatus.mockResolvedValue(statusFixture);
    });

    it("shows the memory percent in the ring", async () => {
        const ring = await renderRing();
        expect(ring.textContent).toContain("12");
        expect(ring.getAttribute("aria-label")).toBe("记忆 232/2000 (12%)");
    });

    it("uses language-appropriate capacity parentheses", async () => {
        render(<MemoryUsageRing theme={theme} themeMode="light" lang="en" size={20} />);
        const ring = await screen.findByTestId("memory-usage-ring");
        expect(ring.getAttribute("aria-label")).toBe("Memory 232/2000 (12%)");
        fireEvent.mouseEnter(ring);
        expect((await screen.findByTestId("memory-usage-card-header")).textContent).toBe("232/2000 (12%)");
    });

    it("opens the composition card on hover with capacity, states, and categories", async () => {
        const ring = await renderRing();
        fireEvent.mouseEnter(ring);

        const card = await screen.findByTestId("memory-usage-card");
        expect(card.getAttribute("aria-label")).toBe("记忆占用");
        // Portaled outside #App: it must carry the theme attribute itself.
        expect(card.getAttribute("data-ai-theme")).toBe("light");
        expect(screen.getByTestId("memory-usage-card-header").textContent).toBe("232/2000（12%）");
        expect(screen.getByTestId("memory-usage-card-fill").style.width).toBe("12%");

        // Lifecycle composition: zero rows (archived) stay out, real rows show.
        expect(screen.getByTestId("memory-usage-state-recallable").textContent).toContain("218");
        expect(screen.getByTestId("memory-usage-state-task_management").textContent).toContain("任务记录");
        expect(screen.getByTestId("memory-usage-state-task_management").textContent).toContain("6");
        expect(screen.getByTestId("memory-usage-state-dormant").textContent).toContain("8");
        expect(screen.queryByTestId("memory-usage-state-archived")).toBeNull();
        expect(screen.getByTestId("memory-usage-state-embedder").textContent).toContain("已启用");

        // Categories are sorted by count, known ids are labelled, unknown ids
        // pass through, and the overflow row counts the rest.
        const cardEl = screen.getByTestId("memory-usage-card");
        const order = Array.from(cardEl.querySelectorAll<HTMLElement>('[data-testid^="memory-usage-category-"]'))
            .map(el => el.getAttribute("data-testid")?.replace("memory-usage-category-", ""));
        expect(order).toEqual([
            "user_fact",
            "project_knowledge",
            "preference",
            "self_identity",
            "instruction",
            "unknown_cat",
            "task_artifact",
            "more",
        ]);
        expect(screen.getByTestId("memory-usage-category-user_fact").textContent).toContain("用户事实");
        expect(screen.getByTestId("memory-usage-category-user_fact").textContent).toContain("41%");
        expect(screen.getByTestId("memory-usage-category-unknown_cat").textContent).toContain("unknown_cat");
        expect(screen.getByTestId("memory-usage-category-more").textContent).toContain("另有 1 类");
    });

    it("keeps the card open while the pointer moves onto it, then closes after the grace", async () => {
        const ring = await renderRing();
        fireEvent.mouseEnter(ring);
        const card = await screen.findByTestId("memory-usage-card");

        fireEvent.mouseLeave(ring);
        fireEvent.mouseEnter(card);
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 260)); });
        expect(screen.queryByTestId("memory-usage-card")).not.toBeNull();

        fireEvent.mouseLeave(card);
        await waitFor(() => expect(screen.queryByTestId("memory-usage-card")).toBeNull(), { timeout: 1200 });
    });

    it("carries the dark theme root onto the portal", async () => {
        const host = document.createElement("div");
        host.setAttribute("data-ai-theme", "dark");
        host.setAttribute("data-ai-dark-scheme", "graphite");
        document.body.appendChild(host);
        render(<MemoryUsageRing theme={theme} themeMode="dark" lang="zh-Hans" size={20} />, { container: host });

        fireEvent.mouseEnter(await screen.findByTestId("memory-usage-ring"));
        const card = await screen.findByTestId("memory-usage-card");
        expect(card.getAttribute("data-ai-theme")).toBe("dark");
        expect(card.getAttribute("data-ai-dark-scheme")).toBe("graphite");
        expect(card.getAttribute("data-ai-light-scheme")).toBeNull();
    });

    it("follows the ring on resize and closes only when the anchor is gone", async () => {
        const ring = await renderRing();
        const box = { x: 900, y: 600, width: 20, height: 20, top: 600, right: 920, bottom: 620, left: 900, toJSON: () => ({}) } as DOMRect;
        const rectSpy = vi.spyOn(ring, "getBoundingClientRect").mockReturnValue(box);
        fireEvent.mouseEnter(ring);
        await screen.findByTestId("memory-usage-card");

        fireEvent(window, new Event("resize"));
        expect(screen.queryByTestId("memory-usage-card")).not.toBeNull();

        rectSpy.mockReturnValue({ ...box, width: 0, height: 0 } as DOMRect);
        fireEvent(window, new Event("resize"));
        await waitFor(() => expect(screen.queryByTestId("memory-usage-card")).toBeNull());
        rectSpy.mockRestore();
    });

    it("closes the card on Escape", async () => {
        const ring = await renderRing();
        fireEvent.mouseEnter(ring);
        await screen.findByTestId("memory-usage-card");

        fireEvent.keyDown(document, { key: "Escape" });
        await waitFor(() => expect(screen.queryByTestId("memory-usage-card")).toBeNull());
    });

    it("shows an empty composition when the store has no entries", async () => {
        getMemoryStatus.mockResolvedValue({
            total_entries: 0,
            max_capacity: 2000,
            capacity_percent: 0,
            embedder_active: false,
            categories: [],
        });
        const ring = await renderRing();
        fireEvent.mouseEnter(ring);

        await screen.findByTestId("memory-usage-card");
        expect(screen.getByTestId("memory-usage-empty").textContent).toContain("暂无记忆数据");
        expect(screen.queryByTestId("memory-usage-category-more")).toBeNull();
        expect(screen.getByTestId("memory-usage-state-embedder").textContent).toContain("未启用");
    });

    it("refreshes immediately when memory:compressed or memory:pipeline_completed fires", async () => {
        getMemoryStatus
            .mockResolvedValueOnce({ ...statusFixture, total_entries: 538, capacity_percent: 26.9 })
            .mockResolvedValueOnce({ ...statusFixture, total_entries: 219, capacity_percent: 11.0 });

        const ring = await renderRing();
        expect(ring.getAttribute("aria-label")).toBe("记忆 538/2000 (27%)");

        await act(async () => {
            listeners.get("memory:compressed")?.forEach((fn) => fn());
        });
        await waitFor(() => {
            expect(ring.getAttribute("aria-label")).toBe("记忆 219/2000 (11%)");
        });
    });
});

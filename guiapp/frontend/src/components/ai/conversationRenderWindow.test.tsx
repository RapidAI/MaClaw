import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useRef } from "react";
import { describe, expect, it } from "vitest";
import {
    CONVERSATION_RENDER_MIN_MOUNTED_ROWS,
    conversationRenderCanWindow,
    conversationRenderLoadStart,
    conversationRenderRowHeightPx,
    conversationRenderTrimCeilingPx,
    conversationRenderTrimStart,
    conversationRenderTurnStart,
    scrollTopDeltaCssPx,
    TRANSCRIPT_WINDOW_ADJUSTING_ATTR,
} from "./conversationRenderWindow";
import { useConversationRenderWindow } from "./useConversationRenderWindow";

interface Row {
    id: string;
    role: string;
    content: string;
}

function userRows(count: number): Row[] {
    return Array.from({ length: count }, (_, index) => ({ id: `m${index}`, role: "user", content: `body ${index}` }));
}

function alternating(count: number): Row[] {
    return Array.from({ length: count }, (_, index) => ({
        id: `m${index}`,
        role: index % 2 === 0 ? "user" : "assistant",
        content: `body ${index}`,
    }));
}

describe("conversationRenderTrimCeilingPx", () => {
    it("allows a long hot window and rejects the million-pixel balloon", () => {
        expect(conversationRenderTrimCeilingPx(758, 40)).toBe(758 * 40 * 8);
        expect(conversationRenderTrimCeilingPx(5000, 400)).toBe(1_000_000);
    });
});

describe("scrollTopDeltaCssPx", () => {
    function scaledBox(visualHeight: number, cssHeight: number): HTMLElement {
        const el = document.createElement("div");
        el.getBoundingClientRect = () => ({
            top: 0, bottom: visualHeight, left: 0, right: 10, width: 10, height: visualHeight, x: 0, y: 0, toJSON() { return {}; },
        });
        Object.defineProperty(el, "clientHeight", { value: cssHeight });
        return el;
    }

    it("converts a viewport wheel delta into local CSS pixels", () => {
        const box = scaledBox(200, 100);
        expect(scrollTopDeltaCssPx(40, box)).toBe(20);
        expect(scrollTopDeltaCssPx(-40, box)).toBe(-20);
        expect(scrollTopDeltaCssPx(40, scaledBox(100, 100))).toBe(40);
        expect(scrollTopDeltaCssPx(Number.NaN, box)).toBe(0);
    });
});

describe("conversation row paint", () => {
    it("keeps mounted transcript rows painted instead of skipping them", () => {
        const css = readFileSync(resolve(dirname(fileURLToPath(import.meta.url)), "../../styles/partials/05-conversation-layout.css"), "utf8");
        expect(css).toMatch(/\.mc-conversation-body > \[data-testid\^='assistant-chat-user-'\],\s*\.mc-conversation-body > \[data-testid\^='assistant-chat-ai-'\] \{\s*content-visibility: visible;\s*\}/);
    });
});

describe("conversationRenderTurnStart", () => {
    it("walks back to the user row that opens the turn", () => {
        expect(conversationRenderTurnStart(alternating(20), 9)).toBe(8);
        expect(conversationRenderTurnStart(alternating(20), 8)).toBe(8);
    });

    it("floors at the transcript head when no user row precedes the index", () => {
        const messages = Array.from({ length: 5 }, (_, index) => ({ id: `a${index}`, role: "assistant" }));
        expect(conversationRenderTurnStart(messages, 3)).toBe(0);
        expect(conversationRenderTurnStart(messages, 0)).toBe(0);
    });

    it("skips guideInjection, btwQuery, and goalChecklist rows inside the active round", () => {
        const messages = [
            { id: "u0", role: "user" },
            { id: "a0", role: "assistant" },
            { id: "u1", role: "user" },
            { id: "g1", role: "user", kind: "goalChecklist" },
            { id: "a1", role: "assistant" },
            { id: "btw1", role: "user", kind: "btwQuery" },
            { id: "steer1", role: "user", kind: "guideInjection" },
        ];
        expect(conversationRenderTurnStart(messages, 6)).toBe(2);
        expect(conversationRenderTurnStart(messages, 5)).toBe(2);
        expect(conversationRenderTurnStart(messages, 4)).toBe(2);
        expect(conversationRenderTurnStart(messages, 3)).toBe(2);
    });
});

describe("conversationRenderTrimStart", () => {
    it("stands down while the transcript still fits four screens", () => {
        const messages = userRows(40);
        expect(conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 2000 })).toBeNull();
        expect(conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 1000 })).toBeNull();
    });

    it("keeps about three screens of rows and drops the rest", () => {
        const messages = userRows(40);
        const next = conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 4000 });
        expect(next).toBe(25);
        expect(messages.length - (next as number)).toBe(15);
    });

    it("never starts the window inside a turn", () => {
        const messages = alternating(40);
        const next = conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 4000 });
        // Candidate 25 is an assistant row; the turn's user row is 24.
        expect(next).toBe(24);
        expect(messages[next as number].role).toBe("user");
    });

    it("keeps a long final turn whole", () => {
        const messages: Row[] = [
            ...userRows(20),
            { id: "turn", role: "user", content: "long turn" },
            ...Array.from({ length: 19 }, (_, index) => ({ id: `a${index}`, role: "assistant", content: "step" })),
        ];
        const next = conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 4000 });
        expect(next).toBe(20);
    });

    it("keeps a long final turn whole when followed by a guideInjection steer", () => {
        const messages = [
            ...userRows(20),
            { id: "turn", role: "user", content: "long turn" },
            ...Array.from({ length: 9 }, (_, index) => ({ id: `a${index}`, role: "assistant", content: "step" })),
            { id: "steer", role: "user", kind: "guideInjection", content: "为什么折腾q6?" },
        ];
        const next = conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 710, contentPx: 26276 });
        expect(next).toBe(20);
    });

    it("refuses to unmount down to a couple of rows", () => {
        const messages = userRows(CONVERSATION_RENDER_MIN_MOUNTED_ROWS);
        expect(conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 40000 })).toBeNull();
    });

    it("does nothing when the whole transcript is already mounted above the window", () => {
        const messages = userRows(40);
        expect(conversationRenderTrimStart({ messages, windowStart: 38, viewportPx: 500, contentPx: 4000 })).toBeNull();
    });

    it("needs a measurable viewport", () => {
        const messages = userRows(40);
        expect(conversationRenderCanWindow(0)).toBe(false);
        expect(conversationRenderTrimStart({ messages, windowStart: 0, viewportPx: 0, contentPx: 4000 })).toBeNull();
    });
});

describe("conversationRenderLoadStart", () => {
    it("pulls about three screens of older rows per batch", () => {
        const messages = userRows(40);
        // 16 mounted rows, 1600px: ~100px rows, so a 1500px batch is 15 rows.
        expect(conversationRenderLoadStart({ messages, windowStart: 24, viewportPx: 500, contentPx: 1600 })).toBe(9);
    });

    it("aligns the batch to a user turn start", () => {
        const messages = alternating(40);
        const next = conversationRenderLoadStart({ messages, windowStart: 24, viewportPx: 500, contentPx: 1600 });
        expect(next).toBe(8);
        expect(messages[next as number].role).toBe("user");
    });

    it("stops at the head of the transcript", () => {
        const messages = userRows(40);
        expect(conversationRenderLoadStart({ messages, windowStart: 0, viewportPx: 500, contentPx: 1600 })).toBeNull();
        expect(conversationRenderLoadStart({ messages, windowStart: 3, viewportPx: 500, contentPx: 1600 })).toBe(0);
    });

    it("floors the row height so a degenerate layout cannot divide by zero", () => {
        expect(conversationRenderRowHeightPx(0, 10)).toBeGreaterThan(0);
        const messages = userRows(40);
        // contentPx 0 means "nothing measured yet": the floor turns the batch
        // into the whole prefix instead of a NaN index.
        expect(conversationRenderLoadStart({ messages, windowStart: 30, viewportPx: 500, contentPx: 0 })).toBe(0);
    });
});

function renderIdleWindow(messages: Row[]) {
    function IdleProbe({ rows }: { rows: Row[] }) {
        const containerRef = useRef<HTMLDivElement | null>(null);
        const window = useConversationRenderWindow({
            containerRef,
            messages: rows,
            conversationKey: "probe",
            enabled: true,
        });
        return (
            <div ref={containerRef} data-testid="scroll">
                <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                <div className="mc-conversation-body">
                    {rows.slice(window.windowStart).map((message) => (
                        <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                    ))}
                </div>
                <span data-testid="start">{window.windowStart}</span>
            </div>
        );
    }
    const view = render(<IdleProbe rows={messages} />);
    return {
        rerender: (rows: Row[]) => view.rerender(<IdleProbe rows={rows} />),
    };
}

function Probe({ messages }: { messages: Row[] }) {
    const containerRef = useRef<HTMLDivElement | null>(null);
    const window = useConversationRenderWindow({
        containerRef,
        messages,
        conversationKey: "probe",
        enabled: true,
    });
    return (
        <div ref={containerRef} data-testid="scroll">
            <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
            <div className="mc-conversation-body">
                {messages.slice(window.windowStart).map((message) => (
                    <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                ))}
            </div>
            <span data-testid="start">{window.windowStart}</span>
            <button type="button" data-testid="reveal" onClick={() => window.revealMessage("m10")} />
        </div>
    );
}

/** 500px viewport, 100px per mounted row: four screens is 2000px. */
function mockPaneLayout(container: HTMLElement, bodyTop = 0) {
    Object.defineProperty(container, "clientHeight", { configurable: true, value: 500 });
    Object.defineProperty(container, "scrollHeight", {
        configurable: true,
        get: () => container.querySelectorAll('[data-testid^="row-"]').length * 100
            + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0),
    });
    const body = container.querySelector(".mc-conversation-body") as HTMLElement;
    body.getBoundingClientRect = () => ({ top: bodyTop, bottom: bodyTop + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: 0, toJSON: () => ({}) });
    container.getBoundingClientRect = () => ({ top: 0, bottom: 500, left: 0, right: 0, width: 0, height: 500, x: 0, y: 0, toJSON: () => ({}) });
}

describe("useConversationRenderWindow", () => {
    it("keeps every row mounted when the pane has no layout (jsdom, hidden tab)", () => {
        const messages = userRows(40);
        render(<Probe messages={messages} />);
        expect(screen.getByTestId("start").textContent).toBe("0");
        expect(screen.getByTestId("row-m0")).toBeTruthy();
        expect(screen.getByTestId("spacer").style.height).toBe("0px");
    });

    it("trims the head once a measurable, bottom-pinned pane exceeds four screens", async () => {
        const messages = userRows(40);
        const view = render(<Probe messages={messages} />);
        mockPaneLayout(screen.getByTestId("scroll"));

        view.rerender(<Probe messages={[...messages]} />);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(screen.queryByTestId("row-m0")).toBeNull();
        expect(screen.getByTestId("row-m39")).toBeTruthy();
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);
    });

    it("reveals an unmounted row by expanding the window to its turn", async () => {
        const messages = userRows(40);
        const view = render(<Probe messages={messages} />);
        mockPaneLayout(screen.getByTestId("scroll"));
        view.rerender(<Probe messages={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        fireEvent.click(screen.getByTestId("reveal"));

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
        expect(screen.getByTestId("row-m10")).toBeTruthy();
        // The 25 unmounted rows above the old window carried 2500px; the 10
        // left above the revealed turn keep their share instead of zeroing.
        expect(screen.getByTestId("spacer").style.height).toBe("1000px");
    });

    it("mounts the whole prefix when the reader drags into the spacer", async () => {
        const messages = userRows(40);
        const view = render(<Probe messages={messages} />);
        mockPaneLayout(screen.getByTestId("scroll"));
        view.rerender(<Probe messages={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // Parked inside the spacer. Trim-pin left scrollTop on the tail, so
        // the scroll has to leave it or it still reads as pinned.
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container, 4000);
        container.scrollTop = 0;
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));
        expect(screen.getByTestId("row-m0")).toBeTruthy();
        expect(screen.getByTestId("spacer").style.height).toBe("0px");
    });

    it("remounts history when the reader scrolls into the spacer, with no later commit", async () => {
        function ScrollProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const messages = userRows(40);
        const view = render(<ScrollProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        view.rerender(<ScrollProbe rows={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);

        // An idle transcript does not re-render on further scrolling, so the
        // window has to notice the scroll event itself.
        expect(screen.getByTestId("start").textContent).toBe("25");
        mockPaneLayout(container, 4000);
        container.scrollTop = 0;
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));
        expect(screen.getByTestId("row-m0")).toBeTruthy();
        expect(screen.getByTestId("spacer").style.height).toBe("0px");
    });

    it("loads one older batch when a scroll approaches the spacer, without a commit", async () => {
        function ScrollProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const messages = userRows(40);
        const view = render(<ScrollProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        view.rerender(<ScrollProbe rows={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // 100px above the viewport: inside the one-screen load band, not yet
        // inside the spacer (the blank threshold is 40px). Once that batch
        // mounts, the body top jumps above the viewport, as it does when the
        // new rows replace spacer pixels.
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
            const top = start >= 25 ? -100 : -2000;
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        container.scrollTop = 0;
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
        expect(screen.getByTestId("row-m10")).toBeTruthy();
        expect(screen.queryByTestId("row-m0")).toBeNull();
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);
    });

    it("keeps the adjusting attribute until the load spacer shrink has committed", async () => {
        let shrinks = 0;
        let shrinksMissingAttribute = 0;
        function Probe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            const prevSpacer = useRef(window.spacerPx);
            if (window.spacerPx < prevSpacer.current) {
                shrinks += 1;
                if (!containerRef.current?.hasAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR)) shrinksMissingAttribute += 1;
            }
            prevSpacer.current = window.spacerPx;
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const messages = userRows(40);
        const view = render(<Probe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        view.rerender(<Probe rows={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
            const top = start >= 25 ? -100 : -2000;
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        container.scrollTop = 0;
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
        expect(shrinks).toBeGreaterThan(0);
        expect(shrinksMissingAttribute).toBe(0);
        // The layout that sees the shrunk spacer releases the guard.
        expect(container.hasAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR)).toBe(false);
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);
    });

    it("does not measure a scroll that is still pinned to the tail", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        let reads = 0;
        body.getBoundingClientRect = () => {
            reads += 1;
            return { top: 0, bottom: 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: 0, toJSON: () => ({}) };
        };
        // The tail is the scroll position, not the latch ref. A scrollTop of 0
        // is away from the bottom and would be allowed to measure.
        let scrollTop = container.scrollHeight;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        fireEvent.scroll(container);

        expect(reads).toBe(0);
        expect(screen.getByTestId("start").textContent).toBe("25");
    });

    it("mounts history when scrollTop leaves the tail without a scroll event", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // The listener attaches after paint, and this setter does not deliver
        // scroll. After the trim has pinned the tail, the next commit follows
        // the live position. A mark that only a scroll event can set stays
        // clear and trims the reader into the spacer.
        let scrollTop = 0;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        mockPaneLayout(container, 4000);
        rerender([...messages]);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));
        expect(screen.getByTestId("row-m0")).toBeTruthy();
        expect(screen.getByTestId("spacer").style.height).toBe("0px");
    });

    it("keeps trimming a follower when the tail grows and scrollTop does not move", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // Freeze the tail the trim pin wrote. New rows make the distance from
        // the bottom large before the follow pin runs. That is not a gesture,
        // so the window still trims instead of loading the prefix.
        const pinnedAt = container.scrollTop;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => pinnedAt,
            set: () => {},
        });
        rerender(userRows(80));

        await waitFor(() => expect(Number(screen.getByTestId("start").textContent)).toBeGreaterThanOrEqual(25));
        expect(screen.queryByTestId("row-m0")).toBeNull();
    });

    it("keeps trimming when a follow pin advanced scrollTop and the new tail is still below it", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // The follow pin moved scrollTop up to the previous bottom and did not
        // deliver scroll, so the stored position is still the older tail.
        // Growth past that pin looks away. The reader did not scroll up, and
        // the prefix must not come back.
        const advanced = container.scrollTop + 400;
        let scrollTop = advanced;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        rerender(userRows(80));

        await waitFor(() => expect(Number(screen.getByTestId("start").textContent)).toBeGreaterThanOrEqual(25));
        expect(screen.queryByTestId("row-m0")).toBeNull();
    });

    it("trims when scrollTop arrives on the tail without a scroll event", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        let scrollTop = 0;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        mockPaneLayout(container, 4000);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));

        scrollTop = container.scrollHeight;
        mockPaneLayout(container, 0);
        rerender([...messages]);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(screen.queryByTestId("row-m0")).toBeNull();
        expect(screen.getByTestId("row-m39")).toBeTruthy();
    });

    it("does not read layout on a commit that is still a viewport below the body", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        let scrollTop = 0;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
            const top = start >= 25 ? 1000 - scrollTop : -2000;
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        // Records the body edge. A scrollTop past the document end looks pinned.
        scrollTop = 3000;
        fireEvent.scroll(container);
        expect(screen.getByTestId("start").textContent).toBe("25");

        let rects = 0;
        let heights = 0;
        const placed = body.getBoundingClientRect.bind(body);
        body.getBoundingClientRect = () => {
            rects += 1;
            return placed();
        };
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get() {
                heights += 1;
                return container.querySelectorAll('[data-testid^="row-"]').length * 100
                    + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0);
            },
        });
        rerender([...messages]);

        expect(rects).toBe(0);
        expect(heights).toBe(0);
        expect(screen.getByTestId("start").textContent).toBe("25");
    });

    it("mounts history when a scroll lands in the spacer, and keeps it after the listener returns", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);

        // scrollTop 0 is away from the tail. The layout flushed after the
        // listener must not trim the rows this scroll mounted.
        let scrollTop = 0;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        mockPaneLayout(container, 4000);
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));
        expect(screen.getByTestId("row-m0")).toBeTruthy();
        expect(screen.getByTestId("spacer").style.height).toBe("0px");
    });

    it("trims again when a scroll returns to the tail", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        mockPaneLayout(container, 4000);
        container.scrollTop = 0;
        fireEvent.scroll(container);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));

        // Back on the tail. The follow latch is not an input, so this scroll
        // itself drops the prefix; it does not wait for another commit.
        let scrollTop = container.scrollHeight;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(screen.queryByTestId("row-m0")).toBeNull();
        expect(screen.getByTestId("row-m39")).toBeTruthy();
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);
    });

    it("measures an away scroll only once it is within a viewport of the spacer", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // Body content-Y stays at 1000px until a batch replaces spacer pixels.
        let scrollTop = 0;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
            const top = start >= 25 ? 1000 - scrollTop : -2000;
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        // Away, but still a full screen below the body: this records the edge.
        // A scrollTop past the document end would look pinned and skip it.
        scrollTop = 3000;
        fireEvent.scroll(container);
        expect(screen.getByTestId("start").textContent).toBe("25");

        let reads = 0;
        const placed = body.getBoundingClientRect.bind(body);
        body.getBoundingClientRect = () => {
            reads += 1;
            return placed();
        };
        // bottom 1000 + viewport 500. 2000 is still below that edge.
        scrollTop = 2000;
        fireEvent.scroll(container);
        expect(reads).toBe(0);
        expect(screen.getByTestId("start").textContent).toBe("25");

        // 1400 is inside the one-screen band (offset -400). One batch, then stop.
        scrollTop = 1400;
        fireEvent.scroll(container);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
        expect(reads).toBeGreaterThan(0);
        expect(screen.queryByTestId("row-m0")).toBeNull();
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);
    });

    it("ignores a scroll re-entered while a load still has the old spacer", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        const spacerHeight = parseFloat(screen.getByTestId("spacer").style.height);
        expect(spacerHeight).toBeGreaterThan(0);

        let trapping = false;
        let trapped = false;
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
            const top = trapping ? 4000 : (start >= 25 ? -100 : -2000);
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get() {
                const rows = container.querySelectorAll('[data-testid^="row-"]').length;
                const spacer = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                // The new rows are in the DOM and the previous spacer has not shrunk.
                if (!trapped && rows > 15 && spacer >= spacerHeight) {
                    trapped = true;
                    trapping = true;
                    container.dispatchEvent(new Event("scroll"));
                    trapping = false;
                }
                return rows * 100 + spacer;
            },
        });
        container.scrollTop = 0;
        fireEvent.scroll(container);

        expect(trapped).toBe(true);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
        expect(screen.getByTestId("row-m10")).toBeTruthy();
        expect(screen.queryByTestId("row-m0")).toBeNull();
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeGreaterThan(0);
    });

    it("reverts a trim when an away scroll during the collapsed document is followed by a pinned clamp", async () => {
        const messages = userRows(40);
        const { rerender } = renderIdleWindow(messages);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        rerender([...messages]);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        const spacerHeight = screen.getByTestId("spacer").style.height;
        expect(parseFloat(spacerHeight)).toBeGreaterThan(0);

        // The trim pin already parked scrollTop on the tail. Later writes must
        // not deliver scroll on their own; the hole dispatches the two readings.
        let scrollTop = container.scrollTop;
        Object.defineProperty(container, "scrollTop", {
            configurable: true,
            get: () => scrollTop,
            set: (value: number) => { scrollTop = Number(value) || 0; },
        });
        let escaped = false;
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const top = escaped ? -2000 : 0;
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        let trapped = false;
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get() {
                const rows = container.querySelectorAll('[data-testid^="row-"]').length;
                const spacer = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                const height = rows * 100 + spacer;
                // The second trim's correction: rows already unmounted, spacer not grown.
                // Re-entry from isAway must return this height and not dispatch again.
                if (trapped || rows > 20 || spacer < parseFloat(spacerHeight)) return height;
                trapped = true;
                scrollTop = 0;
                container.dispatchEvent(new Event("scroll"));
                scrollTop = height - container.clientHeight;
                container.dispatchEvent(new Event("scroll"));
                scrollTop = 0;
                escaped = true;
                return height;
            },
        });

        rerender(userRows(80));

        expect(trapped).toBe(true);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(screen.getByTestId("spacer").style.height).toBe(spacerHeight);
        expect(screen.getByTestId("row-m25")).toBeTruthy();
        expect(screen.getByTestId("row-m64")).toBeTruthy();
        expect(screen.queryByTestId("row-m0")).toBeNull();
    });

    it("does not treat a scaled gap inside the blank threshold as the spacer", async () => {
        const messages = userRows(40);
        const view = render(<Probe messages={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        view.rerender(<Probe messages={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

        // Visual gap is 50px, but the scroller's box is twice its CSS height
        // (ui-scale 2). 25 CSS px is inside the 40px blank threshold, so this
        // is one batch. Once that batch mounts, the body top jumps above the
        // viewport the way production does when new rows replace spacer pixels.
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        body.getBoundingClientRect = () => {
            const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
            const top = start >= 25 ? 50 : -2000;
            return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
        };
        container.getBoundingClientRect = () => ({ top: 0, bottom: 1000, left: 0, right: 0, width: 0, height: 1000, x: 0, y: 0, toJSON: () => ({}) });
        container.scrollTop = 0;
        fireEvent.scroll(container);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
        // 15 rows came back (1500px). The spacer keeps the other 1000px.
        // A blank mount would have zeroed it and jumped straight to 0.
        expect(screen.getByTestId("spacer").style.height).toBe("1000px");
    });

    it("grows the spacer in the same commit that unmounts the prefix", async () => {
        const messages = userRows(40);
        const hole = { current: false };
        function MeasuredProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            if (window.windowStart > 0 && window.spacerPx <= 0) hole.current = true;
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const view = render(<MeasuredProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => container.querySelectorAll('[data-testid^="assistant-chat-user-"]').length * 100
                + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0),
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        messages.forEach((message, index) => {
            const row = body.querySelector(`[data-testid="assistant-chat-user-${message.id}"]`) as HTMLElement;
            row.getBoundingClientRect = () => ({
                top: index * 100,
                bottom: (index + 1) * 100,
                left: 0,
                right: 0,
                width: 0,
                height: 100,
                x: 0,
                y: index * 100,
                toJSON: () => ({}),
            });
        });

        view.rerender(<MeasuredProbe rows={[...messages]} />);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        // 25 prefix rows at 100px, applied with the unmount rather than after a collapsed frame.
        expect(screen.getByTestId("spacer").style.height).toBe("2500px");
        expect(hole.current).toBe(false);
        expect(screen.queryByTestId("assistant-chat-user-m0")).toBeNull();
        expect(screen.getByTestId("assistant-chat-user-m39")).toBeTruthy();
    });

    it("stores the prefix in CSS pixels when the app scale doubles visual rects", async () => {
        const messages = userRows(40);
        const hole = { current: false };
        function ScaledProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            if (window.windowStart > 0 && window.spacerPx <= 0) hole.current = true;
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const view = render(<ScaledProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => container.querySelectorAll('[data-testid^="assistant-chat-user-"]').length * 100
                + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0),
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        messages.forEach((message, index) => {
            const row = body.querySelector(`[data-testid="assistant-chat-user-${message.id}"]`) as HTMLElement;
            Object.defineProperty(row, "offsetHeight", { configurable: true, value: 100 });
            row.getBoundingClientRect = () => ({
                top: index * 200,
                bottom: index * 200 + 200,
                left: 0,
                right: 0,
                width: 0,
                height: 200,
                x: 0,
                y: index * 200,
                toJSON: () => ({}),
            });
        });

        view.rerender(<ScaledProbe rows={[...messages]} />);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        // Visual span is 25 * 200. offsetHeight/rect is 100/200, so the spacer stays 2500 CSS px.
        expect(screen.getByTestId("spacer").style.height).toBe("2500px");
        expect(hole.current).toBe(false);
    });

    it("prefers offsetTop CSS pixels over a doubled visual rect", async () => {
        const messages = userRows(40);
        function OffsetProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const view = render(<OffsetProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => container.querySelectorAll('[data-testid^="assistant-chat-user-"]').length * 100
                + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0),
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        messages.forEach((message, index) => {
            const row = body.querySelector(`[data-testid="assistant-chat-user-${message.id}"]`) as HTMLElement;
            Object.defineProperty(row, "offsetParent", { configurable: true, value: body });
            Object.defineProperty(row, "offsetHeight", { configurable: true, value: 100 });
            Object.defineProperty(row, "offsetTop", { configurable: true, value: index * 100 });
            row.getBoundingClientRect = () => ({
                top: index * 200,
                bottom: index * 200 + 200,
                left: 0,
                right: 0,
                width: 0,
                height: 200,
                x: 0,
                y: index * 200,
                toJSON: () => ({}),
            });
        });

        view.rerender(<OffsetProbe rows={[...messages]} />);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        // 25 rows at offsetTop 100px. The doubled rects must not win.
        expect(screen.getByTestId("spacer").style.height).toBe("2500px");
    });

    it("adds the leading row margin the border box does not include", async () => {
        const messages = userRows(40);
        function MarginProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message, index) => (
                            <div key={message.id} data-testid={`assistant-chat-user-${message.id}`} style={{ margin: "18px 0" }}>{message.content}{index}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const view = render(<MarginProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => container.querySelectorAll('[data-testid^="assistant-chat-user-"]').length * 100
                + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0),
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        messages.forEach((message, index) => {
            const row = body.querySelector(`[data-testid="assistant-chat-user-${message.id}"]`) as HTMLElement;
            // 100px border box, 18px collapsed gap. The first margin sits above the span.
            row.getBoundingClientRect = () => ({
                top: index * 118,
                bottom: index * 118 + 100,
                left: 0,
                right: 0,
                width: 0,
                height: 100,
                x: 0,
                y: index * 118,
                toJSON: () => ({}),
            });
        });

        view.rerender(<MarginProbe rows={[...messages]} />);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        // 25 boxes + 24 gaps + the leading 18px. The trailing 18px collapses with the kept row.
        expect(screen.getByTestId("spacer").style.height).toBe("2950px");
    });

    it("measures a wrapped row from its direct child, not the nested testid", async () => {
        const messages = userRows(40);
        const hole = { current: false };
        function WrappedProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            if (window.windowStart > 0 && window.spacerPx <= 0) hole.current = true;
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-wrap={message.id}>
                                <div data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            </div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const view = render(<WrappedProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => container.querySelectorAll("[data-wrap]").length * 100
                + (parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0),
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        messages.forEach((message, index) => {
            const row = body.querySelector(`[data-wrap="${message.id}"]`) as HTMLElement;
            row.getBoundingClientRect = () => ({
                top: index * 100,
                bottom: (index + 1) * 100,
                left: 0,
                right: 0,
                width: 0,
                height: 100,
                x: 0,
                y: index * 100,
                toJSON: () => ({}),
            });
        });

        view.rerender(<WrappedProbe rows={[...messages]} />);

        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
        expect(screen.getByTestId("spacer").style.height).toBe("2500px");
        expect(hole.current).toBe(false);
    });

    it("puts the prefix back when the scroll-height delta is corrupt", async () => {
        const messages = userRows(40);
        const trimmed = { current: false };
        function WatchingProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const window = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "probe",
                enabled: true,
            });
            if (window.windowStart > 0) trimmed.current = true;
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(window.windowStart).map((message) => (
                            <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{window.windowStart}</span>
                </div>
            );
        }
        const view = render(<WatchingProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => (container.querySelectorAll('[data-testid^="row-"]').length > 20 ? 2_000_000 : 1000),
        });

        view.rerender(<WatchingProbe rows={[...messages]} />);

        await waitFor(() => expect(trimmed.current).toBe(true));
        expect(screen.getByTestId("start").textContent).toBe("0");
        expect(screen.getByTestId("spacer").style.height).toBe("0px");
        expect(screen.getByTestId("row-m0")).toBeTruthy();
        expect(screen.getByTestId("row-m39")).toBeTruthy();
    });

    /**
     * Harness for rows whose async content (images, diagrams) has not
     * re-laid out yet when a load correction measures them: 100px while
     * settled, 30px right after a remount. Geometry lives on prototype
     * getters so remounted rows carry it without per-node re-stubbing.
     */
    function installAsyncRowGeometry(options: {
        shrunk: { current: boolean };
        shrunkHeight?: number;
        settledHeight?: number;
        shouldShrink?: (index: number) => boolean;
    }) {
        const settled = options.settledHeight ?? 100;
        const shrunk = options.shrunkHeight ?? 30;
        const shouldShrink = options.shouldShrink ?? ((index: number) => index >= 10 && index < 25);
        const rowIndex = (el: HTMLElement): number => {
            const testId = el.getAttribute?.("data-testid") || "";
            const match = /^assistant-chat-user-m(\d+)$/.exec(testId);
            return match ? Number(match[1]) : -1;
        };
        const heightFor = (el: HTMLElement): number => {
            const index = rowIndex(el);
            if (index < 0) return 0;
            if (options.shrunk.current && shouldShrink(index)) return shrunk;
            return settled;
        };
        const sentinelParent = {};
        const descriptors: Array<[string, PropertyDescriptor | undefined]> = [];
        const override = (name: string, getter: (el: HTMLElement) => unknown) => {
            descriptors.push([name, Object.getOwnPropertyDescriptor(HTMLElement.prototype, name)]);
            Object.defineProperty(HTMLElement.prototype, name, {
                configurable: true,
                get(this: HTMLElement) {
                    return getter(this);
                },
            });
        };
        override("offsetHeight", (el) => heightFor(el));
        override("offsetTop", (el) => {
            const index = rowIndex(el);
            return index < 0 ? 0 : index * settled;
        });
        override("offsetParent", (el) => (rowIndex(el) < 0 ? null : sentinelParent));
        return () => {
            for (const [name, descriptor] of descriptors) {
                if (descriptor) Object.defineProperty(HTMLElement.prototype, name, descriptor);
                else delete (HTMLElement.prototype as unknown as Record<string, unknown>)[name];
            }
        };
    }

    it("shrinks the spacer by the settled trim-time heights, not the remount measurement", async () => {
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk });
        try {
            const messages = userRows(40);
            function AsyncProbe({ rows }: { rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const window = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "probe",
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(window.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{window.windowStart}</span>
                    </div>
                );
            }
            const view = render(<AsyncProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            const body = container.querySelector(".mc-conversation-body") as HTMLElement;

            view.rerender(<AsyncProbe rows={[...messages]} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
            expect(screen.getByTestId("spacer").style.height).toBe("2500px");

            // Rows re-mount at their pre-layout height: images and diagrams
            // have not decoded yet. The trim-time ledger still owes the
            // spacer their settled 100px each.
            shrunk.current = true;
            body.getBoundingClientRect = () => {
                const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
                const top = start >= 25 ? -100 : -2000;
                return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
            };
            container.scrollTop = 2000;
            fireEvent.scroll(container);

            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
            // 15 rows mounted measuring 30px each (450px). The spacer must
            // release their settled heights — 1500px — not the 450px the
            // mount-time measurement sees. The measured-shrink behavior
            // leaves 1050px of phantom blank in the spacer: the white band a
            // scroll-up walks into.
            await waitFor(() => expect(screen.getByTestId("spacer").style.height).toBe("1000px"));
        } finally {
            restore();
        }
    });

    it("keeps the spacer exactly at the ledger sum across chained scroll-up batches", async () => {
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk, shouldShrink: (index) => index < 45 });
        try {
            const messages = userRows(60);
            function ChainProbe({ rows }: { rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const window = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "probe",
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(window.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{window.windowStart}</span>
                    </div>
                );
            }
            const view = render(<ChainProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            const body = container.querySelector(".mc-conversation-body") as HTMLElement;
            // The band is one viewport deep: as soon as a batch lands the mock
            // parks the body a full screen below it, so each scroll round
            // mounts exactly one batch and the intermediate state is visible.
            let stopAt = 45;
            body.getBoundingClientRect = () => {
                const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
                const top = start >= stopAt ? -100 : -2000;
                return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
            };
            const startNow = () => Number(screen.getByTestId("start").textContent);
            const spacerNow = () => parseFloat(screen.getByTestId("spacer").style.height) || 0;

            view.rerender(<ChainProbe rows={[...messages]} />);
            await waitFor(() => expect(startNow()).toBe(45));
            expect(spacerNow()).toBe(4500);

            // Rows remount at 30px before their async content re-lays out, so
            // batch sizes vary with the mixed mounted heights. The invariant
            // does not depend on the batching: after EVERY round the spacer is
            // exactly 100px per unmounted row — the settled trim-time heights —
            // never the mount-time 30px measurement. The pre-fix behavior left
            // the 70px-per-row shortfall in the spacer as phantom blank.
            shrunk.current = true;
            for (let round = 0; round < 8 && startNow() > 0; round += 1) {
                stopAt = startNow() - 1;
                // Park low in the transcript: jsdom does not clamp scrollTop,
                // so a high park overshoots the short shrunk-transcript tail,
                // reads as pinned, and trims the rows back off — impossible in
                // a real browser. Low stays away from the tail across rounds.
                container.scrollTop = 100 + round;
                fireEvent.scroll(container);
                const before = stopAt + 1;
                await waitFor(() => expect(startNow()).toBeLessThan(before));
                expect(spacerNow()).toBe(startNow() * 100);
            }
            expect(startNow()).toBe(0);
            await waitFor(() => expect(spacerNow()).toBe(0));
            expect(screen.getByTestId("assistant-chat-user-m0")).toBeTruthy();
        } finally {
            restore();
        }
    });

    it("zeroes folded-row dead shares at the transcript head with scroll compensation", async () => {
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk, shouldShrink: () => false });
        try {
            const messages = userRows(40);
            function FoldProbe({ rows }: { rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const window = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "probe",
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(window.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{window.windowStart}</span>
                    </div>
                );
            }
            const view = render(<FoldProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            const body = container.querySelector(".mc-conversation-body") as HTMLElement;

            view.rerender(<FoldProbe rows={[...messages]} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
            expect(screen.getByTestId("spacer").style.height).toBe("2500px");

            // The archive fold drops rows m0-m9 out of the live array while
            // they are unmounted. Their 1000px of ledger shares stay in the
            // spacer — correctly, since they are still transcript above the
            // window — but no load can ever remount them.
            view.rerender(<FoldProbe rows={messages.slice(10)} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("15"));
            expect(screen.getByTestId("spacer").style.height).toBe("2500px");

            // One scroll mounts the rest of the live array in a single batch.
            // Rows measure their settled 100px at mount time here, so the
            // mount/shrink compensation cancels exactly; the only net
            // scrollTop movement is the zeroing of the 1000px dead shares.
            body.getBoundingClientRect = () => ({ top: -100, bottom: 3900, left: 0, right: 0, width: 0, height: 4000, x: 0, y: -100, toJSON: () => ({}) });
            container.scrollTop = 1200;
            fireEvent.scroll(container);

            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));
            // Ledger shrink releases 1500px (m10-m24); the 1000px dead share
            // remainder is the nothing-unmounted leftover, zeroed by the
            // invariant — never a permanent blank band above the banner.
            await waitFor(() => expect(screen.getByTestId("spacer").style.height).toBe("0px"));
            // The zeroing is a one-commit 1000px collapse above the reader.
            // Compensation writes it back in the same pass: 1200 - 1000.
            await waitFor(() => expect(container.scrollTop).toBe(200));
        } finally {
            restore();
        }
    });

    it("compensates scrollTop by each correction commit's height delta during a load", async () => {
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk });
        try {
            const messages = userRows(40);
            function CompProbe({ rows }: { rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const window = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "probe",
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={window.spacerRef} style={{ height: window.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(window.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{window.windowStart}</span>
                    </div>
                );
            }
            const view = render(<CompProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            const body = container.querySelector(".mc-conversation-body") as HTMLElement;

            view.rerender(<CompProbe rows={[...messages]} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));

            shrunk.current = true;
            body.getBoundingClientRect = () => {
                const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
                const top = start >= 25 ? -100 : -2000;
                return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
            };
            container.scrollTop = 2000;
            fireEvent.scroll(container);

            await waitFor(() => expect(screen.getByTestId("spacer").style.height).toBe("1000px"));
            // Mount commit inserted 450px (+450), the spacer shrink removed
            // 1500px (-1500): the kept rows end up 1050px higher, so the
            // viewport follows them up by exactly that. When the rows finish
            // re-laying out they grow back by the same 1050px above the
            // reader, restoring the positions — stable at every step.
            expect(container.scrollTop).toBe(950);
        } finally {
            restore();
        }
    });

    it("restores the cached window on the very first render when switching back to a long task", async () => {
        const taskAMessages = Array.from({ length: 40 }, (_, i) => ({ id: `a${i}`, role: "user", content: `A ${i}` }));
        const taskBMessages = Array.from({ length: 5 }, (_, i) => ({ id: `b${i}`, role: "user", content: `B ${i}` }));
        const seenStarts: Array<{ key: string; start: number; spacerPx: number }> = [];

        function SwitchProbe({ convKey, rows }: { convKey: string; rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const win = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: convKey,
                enabled: true,
            });
            seenStarts.push({ key: convKey, start: win.windowStart, spacerPx: win.spacerPx });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(win.windowStart).map((message) => (
                            <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{win.windowStart}</span>
                </div>
            );
        }

        const view = render(<SwitchProbe convKey="task-a" rows={taskAMessages} />);
        const container = screen.getByTestId("scroll");
        mockPaneLayout(container);

        // Trigger trim on task A.
        view.rerender(<SwitchProbe convKey="task-a" rows={[...taskAMessages]} />);
        await waitFor(() => expect(Number(screen.getByTestId("start").textContent)).toBeGreaterThan(0));
        const trimmedStart = Number(screen.getByTestId("start").textContent);
        const trimmedSpacer = parseFloat(screen.getByTestId("spacer").style.height);
        expect(trimmedStart).toBeGreaterThan(0);
        expect(trimmedSpacer).toBeGreaterThan(0);

        // Switch to short task B: spacer resets to 0 on the very first render.
        seenStarts.length = 0;
        view.rerender(<SwitchProbe convKey="task-b" rows={taskBMessages} />);
        expect(seenStarts[0]).toEqual({ key: "task-b", start: 0, spacerPx: 0 });

        // Switch back to task A: cached window must apply on the very first render
        // without flashing windowStart = 0 or mounting the whole transcript.
        seenStarts.length = 0;
        view.rerender(<SwitchProbe convKey="task-a" rows={taskAMessages} />);
        expect(seenStarts[0]).toEqual({ key: "task-a", start: trimmedStart, spacerPx: trimmedSpacer });
        expect(seenStarts.every((entry) => entry.start === trimmedStart)).toBe(true);
        expect(screen.queryByTestId("row-a0")).toBeNull();
    });

    it("shrinks the spacer in the same commit as mounting rows when the ledger is populated", async () => {
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk });
        try {
            const messages = userRows(40);
            const commits: Array<{ start: number; spacerPx: number }> = [];
            function AtomicLoadProbe({ rows }: { rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const win = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "atomic-load",
                    enabled: true,
                });
                commits.push({ start: win.windowStart, spacerPx: win.spacerPx });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(win.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{win.windowStart}</span>
                    </div>
                );
            }
            const view = render(<AtomicLoadProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            view.rerender(<AtomicLoadProbe rows={[...messages]} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
            expect(parseFloat(screen.getByTestId("spacer").style.height)).toBe(2500);

            const body = container.querySelector(".mc-conversation-body") as HTMLElement;
            body.getBoundingClientRect = () => {
                const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
                const top = start >= 25 ? -600 : -2000;
                return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
            };
            commits.length = 0;
            container.scrollTop = 1000;
            fireEvent.scroll(container);

            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
            // Preload triggers at offset -600 (within 1.5 * 500 = 750px) and
            // shrinks the spacer atomically in the same commit as mounting rows
            // 10..24 — never rendering an intermediate commit with start=10 and
            // the old 2500px spacer.
            const firstLoadedCommit = commits.find((entry) => entry.start === 10);
            expect(firstLoadedCommit).toEqual({ start: 10, spacerPx: 1000 });
            expect(commits.some((entry) => entry.start === 10 && entry.spacerPx === 2500)).toBe(false);
        } finally {
            restore();
        }
    });

    it("preserves the height ledger across conversation switches so scrolling up leaves no phantom blank band", async () => {
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk });
        try {
            const taskA = userRows(40);
            const taskB = Array.from({ length: 5 }, (_, i) => ({ id: `b${i}`, role: "user", content: `B ${i}` }));
            function CacheLedgerProbe({ convKey, rows }: { convKey: string; rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const win = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: convKey,
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(win.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{win.windowStart}</span>
                    </div>
                );
            }
            const view = render(<CacheLedgerProbe convKey="task-a" rows={taskA} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            view.rerender(<CacheLedgerProbe convKey="task-a" rows={[...taskA]} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
            expect(parseFloat(screen.getByTestId("spacer").style.height)).toBe(2500);

            // Switch away to task B and back to task A.
            view.rerender(<CacheLedgerProbe convKey="task-b" rows={taskB} />);
            view.rerender(<CacheLedgerProbe convKey="task-a" rows={taskA} />);
            expect(screen.getByTestId("start").textContent).toBe("25");
            expect(parseFloat(screen.getByTestId("spacer").style.height)).toBe(2500);

            // Simulate async rows remounting at 30px instead of settled 100px:
            // with the ledger preserved, spacer still shrinks by 1500px (to 1000px),
            // never leaving a 1050px phantom blank band.
            shrunk.current = true;
            const body = container.querySelector(".mc-conversation-body") as HTMLElement;
            body.getBoundingClientRect = () => {
                const start = Number(container.querySelector('[data-testid="start"]')?.textContent || "0");
                const top = start >= 25 ? -100 : -2000;
                return { top, bottom: top + 4000, left: 0, right: 0, width: 0, height: 4000, x: 0, y: top, toJSON: () => ({}) };
            };
            container.scrollTop = 2000;
            fireEvent.scroll(container);

            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("10"));
            expect(screen.getByTestId("spacer").style.height).toBe("1000px");
        } finally {
            restore();
        }
    });

    it("never trims down to less than a full viewport of DOM rows after a long turn and short new command", async () => {
        // Turn 0..1 (u0 + huge a0 = 2600px), Turn 2..3 (u1 + huge a1 = 2600px),
        // then 6 short trailing rows (u2..u7 = 100px each? No, make u2 = 120px + 5 tiny 10px rows).
        // Total = 5370px, avg = 537px/row, budgetPx = 1500px -> keepRows = 2 -> candidate = 8.
        // Without the suffix guard, trim walks to the new user turn (leaving < 500px visible
        // below a giant blank spacer). With the guard, it steps back to keep a full viewport.
        const messages: Row[] = [
            { id: "u0", role: "user", content: "turn 0" },
            { id: "a0", role: "assistant", content: "long reply 0" },
            { id: "u1", role: "user", content: "turn 1" },
            { id: "a1", role: "assistant", content: "long reply 1" },
            { id: "u2", role: "user", content: "turn 2" },
            { id: "a2", role: "assistant", content: "reply 2" },
            { id: "a3", role: "assistant", content: "reply 3" },
            { id: "a4", role: "assistant", content: "reply 4" },
            { id: "u3", role: "user", content: "new command" },
            { id: "a5", role: "assistant", content: "thinking" },
        ];
        const heights: Record<string, number> = {
            u0: 80, a0: 2500,
            u1: 80, a1: 2500,
            u2: 60, a2: 40, a3: 40, a4: 40,
            u3: 80, a5: 40,
        };
        const totalOf = (ids: string[]) => ids.reduce((sum, id) => sum + (heights[id] ?? 40), 0);

        function SkewedProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const win = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "skewed",
                enabled: true,
            });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(win.windowStart).map((message) => (
                            <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{win.windowStart}</span>
                </div>
            );
        }

        const view = render(<SkewedProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        Object.defineProperty(container, "clientHeight", { configurable: true, value: 500 });
        Object.defineProperty(container, "scrollTop", { configurable: true, value: 0, writable: true });
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => {
                const spacer = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                const mountedIds: string[] = [];
                container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((el) => {
                    const id = el.getAttribute("data-testid")!.replace("assistant-chat-user-", "");
                    mountedIds.push(id);
                });
                return spacer + totalOf(mountedIds);
            },
        });
        const body = container.querySelector(".mc-conversation-body") as HTMLElement;
        const origOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
        const origOffsetTop = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetTop");
        const origOffsetParent = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetParent");
        const applyRects = () => {
            let y = 0;
            body.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((el) => {
                const id = el.getAttribute("data-testid")!.replace("assistant-chat-user-", "");
                const h = heights[id] ?? 40;
                const top = y;
                y += h;
                Object.defineProperty(el, "offsetHeight", { configurable: true, get: () => h });
                Object.defineProperty(el, "offsetTop", { configurable: true, get: () => top });
                Object.defineProperty(el, "offsetParent", { configurable: true, get: () => body });
                (el as HTMLElement).getBoundingClientRect = () => ({
                    top, bottom: top + h, left: 0, right: 0, width: 0, height: h, x: 0, y: top, toJSON: () => ({}),
                });
            });
        };
        try {
            applyRects();
            view.rerender(<SkewedProbe rows={[...messages]} />);
            await waitFor(() => expect(Number(screen.getByTestId("start").textContent)).toBe(2));
            // Must NOT trim to index 4 (u2..a5 = 300px < 500px) or index 8 (u3..a5 = 120px < 500px).
            // Stepping back to index 2 (u1..a5) keeps 2880px mounted (>= 500px viewport).
            expect(screen.getByTestId("assistant-chat-user-u1")).toBeTruthy();
            expect(screen.queryByTestId("assistant-chat-user-u0")).toBeNull();
            expect(screen.getByTestId("spacer").style.height).toBe("2580px");
        } finally {
            if (origOffsetHeight) Object.defineProperty(HTMLElement.prototype, "offsetHeight", origOffsetHeight);
            if (origOffsetTop) Object.defineProperty(HTMLElement.prototype, "offsetTop", origOffsetTop);
            if (origOffsetParent) Object.defineProperty(HTMLElement.prototype, "offsetParent", origOffsetParent);
        }
    });

    it("backfills an older batch when pinned at the bottom with less than a viewport mounted", async () => {
        const messages = userRows(40);
        const shrunk = { current: false };
        const restore = installAsyncRowGeometry({ shrunk, shouldShrink: (index) => index >= 25 });
        try {
            function BackfillProbe({ rows }: { rows: Row[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const win = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "backfill",
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(win.windowStart).map((message) => (
                                <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{win.windowStart}</span>
                    </div>
                );
            }
            const view = render(<BackfillProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            view.rerender(<BackfillProbe rows={[...messages]} />);
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
            expect(parseFloat(screen.getByTestId("spacer").style.height)).toBe(2500);

            // Simulate the mounted tail collapsing below the 500px viewport (15 * 30px = 450px)
            // while still pinned at the bottom.
            shrunk.current = true;
            view.rerender(<BackfillProbe rows={[...messages]} />);

            await waitFor(() => expect(Number(screen.getByTestId("start").textContent)).toBeLessThan(25));
            expect(parseFloat(screen.getByTestId("spacer").style.height)).toBeLessThan(2500);
        } finally {
            restore();
        }
    });

    it("measures prefix rows when a hidden goalChecklist row has no DOM node", async () => {
        type KindRow = Row & { kind?: string };
        const messages: KindRow[] = userRows(40).map((row, index) => (
            index === 10 ? { ...row, kind: "goalChecklist" } : row
        ));
        const restore = installAsyncRowGeometry({ shrunk: { current: false }, shouldShrink: () => false });
        try {
            function HiddenChecklistProbe({ rows }: { rows: KindRow[] }) {
                const containerRef = useRef<HTMLDivElement | null>(null);
                const win = useConversationRenderWindow({
                    containerRef,
                    messages: rows,
                    conversationKey: "hidden-checklist",
                    enabled: true,
                });
                return (
                    <div ref={containerRef} data-testid="scroll">
                        <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                        <div className="mc-conversation-body">
                            {rows.slice(win.windowStart).map((message) => (
                                message.kind === "goalChecklist"
                                    ? null
                                    : <div key={message.id} data-testid={`assistant-chat-user-${message.id}`}>{message.content}</div>
                            ))}
                        </div>
                        <span data-testid="start">{win.windowStart}</span>
                    </div>
                );
            }
            const view = render(<HiddenChecklistProbe rows={messages} />);
            const container = screen.getByTestId("scroll");
            mockPaneLayout(container);
            Object.defineProperty(container, "scrollHeight", {
                configurable: true,
                get: () => {
                    let sum = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                    container.querySelectorAll('[data-testid^="assistant-chat-user-"]').forEach((row) => {
                        sum += (row as HTMLElement).offsetHeight;
                    });
                    return sum;
                },
            });
            view.rerender(<HiddenChecklistProbe rows={[...messages]} />);
            // Wait for trim to index 25. Use a DOM-sibling offsetTop mock below
            // to check exact 2400px, or assert measured span here:
            // installAsyncRowGeometry stamps offsetTop from the testid suffix
            // (0..24 => 2500px span), proving measurePrefixRows succeeded
            // without aborting on the hidden goalChecklist row.
            await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("25"));
            expect(parseFloat(screen.getByTestId("spacer").style.height)).toBe(2500);
        } finally {
            restore();
        }
    });

    it("refuses a fallback scrollHeight-delta trim that leaves less than a viewport mounted", async () => {
        const messages = [
            ...userRows(6),
            { id: "tall-turn", role: "user", content: "tall" },
            { id: "tall-reply", role: "assistant", content: "huge" },
        ];
        function FallbackGuardProbe({ rows }: { rows: Row[] }) {
            const containerRef = useRef<HTMLDivElement | null>(null);
            const win = useConversationRenderWindow({
                containerRef,
                messages: rows,
                conversationKey: "fallback-guard",
                enabled: true,
            });
            return (
                <div ref={containerRef} data-testid="scroll">
                    <div ref={win.spacerRef} style={{ height: win.spacerPx }} data-testid="spacer" />
                    <div className="mc-conversation-body">
                        {rows.slice(win.windowStart).map((message) => (
                            <div key={message.id} data-testid={`row-${message.id}`}>{message.content}</div>
                        ))}
                    </div>
                    <span data-testid="start">{win.windowStart}</span>
                </div>
            );
        }
        const view = render(<FallbackGuardProbe rows={messages} />);
        const container = screen.getByTestId("scroll");
        Object.defineProperty(container, "clientHeight", { configurable: true, value: 500 });
        Object.defineProperty(container, "scrollHeight", {
            configurable: true,
            get: () => {
                const spacer = parseFloat((container.querySelector('[data-testid="spacer"]') as HTMLElement).style.height) || 0;
                const rows = Array.from(container.querySelectorAll('[data-testid^="row-"]'));
                const rowsHeight = rows.reduce((sum, el) => {
                    const testId = el.getAttribute("data-testid") || "";
                    return sum + (testId === "row-tall-turn" || testId === "row-tall-reply" ? 100 : 1000);
                }, 0);
                return spacer + rowsHeight;
            },
        });
        view.rerender(<FallbackGuardProbe rows={[...messages]} />);
        await waitFor(() => expect(screen.getByTestId("start").textContent).toBe("0"));
        expect(parseFloat(screen.getByTestId("spacer").style.height)).toBe(0);
    });
});

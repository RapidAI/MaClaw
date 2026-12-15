import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { lightTheme } from "./aiAssistantPanelTheme";
import { ChatSessionLocator } from "./ChatSessionLocator";
import { isChatTurnBookmarked, resetChatTurnBookmarksForTests } from "./chatTurnBookmarks";

const turns = [
    { id: "long", label: "根据以下宠物规范，开发一个奇安信公司老虎形象，要求写实" },
    { id: "short", label: "继续" },
];

describe("ChatSessionLocator", () => {
    it("opens the rail on hover and jumps when a tick is clicked", () => {
        const onJump = vi.fn();
        const onWarm = vi.fn();
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={onJump} onWarm={onWarm} />);
        const rail = screen.getByTestId("chat-session-locator");
        expect(rail.className).not.toContain("is-open");
        expect(onWarm).not.toHaveBeenCalled();
        const label = rail.querySelector(".chat-session-locator-label") as HTMLElement;
        expect(label.textContent).toBe(turns[0].label);
        expect(label.className).toContain("chat-session-locator-label");

        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        expect(rail.className).toContain("is-open");
        expect(screen.queryByTestId("chat-session-locator-card")).toBeNull();
        expect(onWarm).toHaveBeenCalledTimes(1);
        fireEvent.focus(list);
        expect(onWarm).toHaveBeenCalledTimes(2);
        fireEvent.click(screen.getAllByTestId("chat-session-locator-turn")[1]);
        expect(onJump).toHaveBeenCalledWith("short");
        expect(rail.className).not.toContain("is-open");
    });

    it("leaves focus where it was when a command is clicked", () => {
        const onJump = vi.fn();
        render(
            <>
                <button type="button" data-testid="composer">输入</button>
                <ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={onJump} />
            </>,
        );
        const composer = screen.getByTestId("composer");
        act(() => { composer.focus(); });
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        const row = screen.getAllByTestId("chat-session-locator-turn")[1];
        fireEvent.mouseDown(row);
        fireEvent.click(row);
        expect(onJump).toHaveBeenCalledWith("short");
        expect(rail.className).not.toContain("is-open");
        expect(document.activeElement).toBe(composer);
    });

    it("blurs the rail before the jump so a closing dialog cannot reopen it", () => {
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        const row = screen.getAllByTestId("chat-session-locator-turn")[0];
        act(() => { row.focus(); });
        fireEvent.click(row);
        expect(rail.className).not.toContain("is-open");
        expect(list.contains(document.activeElement)).toBe(false);
    });

    it("asks for older commands on mount only when no command is on screen", () => {
        const onWarm = vi.fn();
        const { rerender } = render(<ChatSessionLocator turns={[]} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} onWarm={onWarm} />);
        expect(screen.queryByTestId("chat-session-locator")).toBeNull();
        expect(onWarm).toHaveBeenCalledTimes(1);
        rerender(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} onWarm={onWarm} />);
        expect(screen.getByTestId("chat-session-locator")).toBeTruthy();
        expect(onWarm).toHaveBeenCalledTimes(1);
    });

    it("closes when the pointer leaves after Escape left focus on the list", () => {
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        const button = screen.getAllByTestId("chat-session-locator-turn")[0];
        act(() => { button.focus(); });
        fireEvent.keyDown(button, { key: "Escape" });
        expect(document.activeElement).toBe(list);
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(button);
        expect(rail.className).toContain("is-open");
        fireEvent.mouseLeave(list);
        expect(rail.className).not.toContain("is-open");
        expect(screen.queryByTestId("chat-session-locator-card")).toBeNull();
    });

    it("closes on Escape without the focus return opening it again", () => {
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        const button = screen.getAllByTestId("chat-session-locator-turn")[0];
        act(() => { button.focus(); });
        fireEvent.keyDown(button, { key: "Escape" });
        expect(rail.className).not.toContain("is-open");
        expect(document.activeElement).toBe(list);
    });

    it("rolls the transcript from the ticks, and keeps the wheel inside an overflowing list", () => {
        const onTranscriptWheel = vi.fn();
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} onTranscriptWheel={onTranscriptWheel} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.wheel(list, { deltaY: -80 });
        expect(onTranscriptWheel).toHaveBeenCalledWith(-80);
        fireEvent.mouseEnter(list);
        Object.defineProperty(list, "scrollHeight", { configurable: true, value: 400 });
        Object.defineProperty(list, "clientHeight", { configurable: true, value: 80 });
        fireEvent.wheel(list, { deltaY: 40 });
        expect(onTranscriptWheel).toHaveBeenCalledTimes(1);
        fireEvent.wheel(list, { deltaY: -40 });
        expect(onTranscriptWheel).toHaveBeenLastCalledWith(-40);
    });

    it("rolls the transcript when the wheel is over the card, but a scrollable card consumes it first", () => {
        const onTranscriptWheel = vi.fn();
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} onTranscriptWheel={onTranscriptWheel} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[0]);
        const current = screen.getByTestId("chat-session-locator-card");
        fireEvent.wheel(current, { deltaY: 24 });
        expect(onTranscriptWheel).toHaveBeenCalledWith(24);
        fireEvent.wheel(current, { deltaY: 0 });
        expect(onTranscriptWheel).toHaveBeenCalledTimes(1);
        // A card clamped small enough to scroll consumes the wheel mid-scroll
        // and only hands off at either end, like the tick list.
        Object.defineProperty(current, "scrollHeight", { configurable: true, value: 300 });
        Object.defineProperty(current, "clientHeight", { configurable: true, value: 100 });
        fireEvent.wheel(current, { deltaY: 20 });
        expect(onTranscriptWheel).toHaveBeenCalledTimes(1);
        Object.defineProperty(current, "scrollTop", { configurable: true, value: 50 });
        fireEvent.wheel(current, { deltaY: -20 });
        expect(onTranscriptWheel).toHaveBeenCalledTimes(1);
        Object.defineProperty(current, "scrollTop", { configurable: true, value: 199 });
        fireEvent.wheel(current, { deltaY: 20 });
        expect(onTranscriptWheel).toHaveBeenLastCalledWith(20);
        fireEvent.wheel(current, { deltaY: -20 });
        expect(onTranscriptWheel).toHaveBeenCalledTimes(2);
    });

    it("keeps the latest command in view until the list is scrolled upward", () => {
        const many = Array.from({ length: 30 }, (_, index) => ({ id: `t${index}`, label: `命令 ${index}` }));
        const { rerender } = render(<ChatSessionLocator turns={many} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        Object.defineProperty(list, "scrollHeight", { configurable: true, value: 800 });
        Object.defineProperty(list, "clientHeight", { configurable: true, value: 200 });
        list.scrollTop = 40;
        fireEvent.scroll(list);
        expect(list.scrollTop).toBe(800);
        rerender(<ChatSessionLocator turns={[...many, { id: "new", label: "新的" }]} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        expect(list.scrollTop).toBe(800);
        fireEvent.mouseEnter(list);
        list.scrollTop = 40;
        fireEvent.scroll(list);
        rerender(<ChatSessionLocator turns={[...many, { id: "new", label: "新的" }, { id: "newer", label: "更新" }]} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        expect(list.scrollTop).toBe(40);
    });

    it("draws each tick at 10px, with the closed row still 18px wide", () => {
        const css = readFileSync(resolve(process.cwd(), "src/components/ai/ChatSessionLocator.css"), "utf8");
        expect(css).toContain("width: 10px;");
        expect(css).toContain("height: 2px;");
        expect(css).toContain("padding: 3px 4px;");
        expect(css).toContain('width: 13px;');
        expect(css).toContain('width: 16px;');
        expect(css).toContain('width: 20px;');
        expect(css).not.toContain("width: 14px;");
        expect(css).not.toContain("max-height: 100%;");
        expect(css).not.toMatch(/\.chat-session-locator\.is-open \.chat-session-locator-label/);
        expect(css).toContain(".chat-session-locator-card");
        expect(css).toContain('data-current-visible="false"');
        expect(css).toContain("left: 8px;");
        expect(css).toContain("left: var(--csl-current-left, calc(100% - 2px));");
        expect(css).toContain("padding-left: 36px !important;");
        expect(css).toContain("align-items: flex-start;");
        expect(css).toContain("justify-content: flex-start;");
        expect(css).not.toContain("right: 16px;");
        expect(css).not.toContain("right: calc(100% - 2px);");
        expect(css).not.toContain("direction: rtl;");
    });

    it("sizes the hover card by its content, not by the ~22px nav containing block", () => {
        const css = readFileSync(resolve(process.cwd(), "src/components/ai/ChatSessionLocator.css"), "utf8");
        const card = css.slice(css.indexOf(".chat-session-locator-card {"), css.indexOf(".chat-session-locator-card:focus-visible"));
        expect(card).toContain("width: max-content;");
        // The nav is only the tick column wide; an auto-width abspos card
        // shrink-to-fits against it and collapses to one glyph per line, and
        // fit-content clamps against that same width and collapses too.
        expect(card).not.toMatch(/width:\s*fit-content/);
        expect(card).toContain("max-width: var(--csl-current-max, 320px);");
        // Excerpt inline code keeps the sentence ink (quiet chip), theme-driven.
        const excerpt = css.slice(css.indexOf(".csl-card-excerpt {"), css.indexOf(".csl-card-chips"));
        expect(excerpt).toContain(".csl-card-excerpt code");
        expect(excerpt).toContain("color-mix(in srgb, var(--csl-text) 6%, var(--csl-bg))");
        expect(excerpt).toContain("font-family: ui-monospace");
    });

    it("brightens the pointed tick, lengthens the two beside it, and shows only that topic", () => {
        const many = ["一", "二", "三", "当前话题", "五", "六", "七"].map((label, index) => ({ id: `t${index}`, label }));
        render(<ChatSessionLocator turns={many} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        const rows = screen.getAllByTestId("chat-session-locator-turn");
        const box = (top: number, height: number) => ({
            top, height, left: 0, right: 0, bottom: top + height, width: 0, x: 0, y: top, toJSON() { return {}; },
        }) as DOMRect;
        // A 2x ancestor transform inflates client rects. The line uses offsetTop.
        vi.spyOn(rail, "getBoundingClientRect").mockReturnValue(box(100, 800));
        Object.defineProperty(rail, "offsetHeight", { configurable: true, value: 400 });
        vi.spyOn(rows[3], "getBoundingClientRect").mockReturnValue(box(260, 16));
        Object.defineProperty(rows[3], "offsetTop", { configurable: true, value: 80 });
        Object.defineProperty(rows[3], "offsetHeight", { configurable: true, value: 8 });
        Object.defineProperty(rows[3], "offsetLeft", { configurable: true, value: 0 });
        Object.defineProperty(rows[3], "offsetWidth", { configurable: true, value: 28 });
        Object.defineProperty(rows[3], "offsetParent", { configurable: true, get: () => rail });
        Object.defineProperty(rail, "offsetLeft", { configurable: true, value: 8 });
        Object.defineProperty(rail, "offsetParent", { configurable: true, get: () => rail.parentElement });
        Object.defineProperty(rail.parentElement as HTMLElement, "clientWidth", { configurable: true, value: 260 });
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(rows[3]);
        expect(rows.map((row) => row.getAttribute("data-near"))).toEqual([null, "2", "1", "0", "1", "2", null]);
        expect(rows[3].getAttribute("aria-current")).toBe("true");
        expect(rows.filter((row) => row.getAttribute("aria-current") === "true")).toHaveLength(1);
        const current = screen.getByTestId("chat-session-locator-card");
        expect(current.textContent).toBe("当前话题");
        expect(current.getAttribute("title")).toBe("当前话题");
        expect(rail.querySelectorAll(".chat-session-locator-card")).toHaveLength(1);
        expect(rail.style.getPropertyValue("--csl-current-top")).toBe("84px");
        expect(rail.style.getPropertyValue("--csl-current-left")).toBe("26px");
        expect(rail.style.getPropertyValue("--csl-current-max")).toBe("214px");

        Object.defineProperty(rows[3], "offsetTop", { configurable: true, value: 130 });
        let scrolled = 10;
        Object.defineProperty(list, "scrollTop", {
            configurable: true,
            get: () => scrolled,
            set: (value) => { scrolled = Number(value); },
        });
        fireEvent.scroll(list);
        expect(rail.style.getPropertyValue("--csl-current-top")).toBe("124px");
        expect(rail.style.getPropertyValue("--csl-current-left")).toBe("26px");
        expect(rail.style.getPropertyValue("--csl-current-max")).toBe("214px");

        act(() => { rows[4].focus(); });
        expect(rows[4].getAttribute("data-near")).toBe("0");
        expect(rows[3].getAttribute("data-near")).toBe("1");
        expect(screen.getByTestId("chat-session-locator-card").textContent).toBe("五");

        act(() => { (document.activeElement as HTMLElement).blur(); });
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(rows[3]);
        fireEvent.mouseLeave(list);
        expect(rail.className).not.toContain("is-open");
        expect(rows.every((row) => row.getAttribute("data-near") == null)).toBe(true);
        expect(screen.queryByTestId("chat-session-locator-card")).toBeNull();
    });

    it("keeps the topic while the pointer moves onto it, and jumps from that line", () => {
        const onJump = vi.fn();
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={onJump} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        const rows = screen.getAllByTestId("chat-session-locator-turn");
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(rows[1]);
        const current = screen.getByTestId("chat-session-locator-card");
        fireEvent.mouseLeave(list, { relatedTarget: current });
        expect(rail.className).toContain("is-open");
        expect(current.textContent).toBe("继续");
        act(() => { rows[1].focus(); });
        fireEvent.mouseLeave(current);
        expect(rail.className).toContain("is-open");
        fireEvent.mouseDown(current);
        fireEvent.click(current);
        expect(onJump).toHaveBeenCalledWith("short");
        expect(rail.className).not.toContain("is-open");
        expect(list.contains(document.activeElement)).toBe(false);
        expect(screen.queryByTestId("chat-session-locator-card")).toBeNull();
    });

    it("keeps a scrolled tick window when the pointer returns from the topic line", () => {
        const many = Array.from({ length: 30 }, (_, index) => ({ id: `t${index}`, label: `命令 ${index}` }));
        const { rerender } = render(<ChatSessionLocator turns={many} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        Object.defineProperty(list, "scrollHeight", { configurable: true, value: 800 });
        Object.defineProperty(list, "clientHeight", { configurable: true, value: 200 });
        fireEvent.mouseEnter(list);
        list.scrollTop = 40;
        fireEvent.scroll(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[0]);
        const current = screen.getByTestId("chat-session-locator-card");
        fireEvent.mouseLeave(list, { relatedTarget: current });
        fireEvent.mouseEnter(list);
        rerender(<ChatSessionLocator turns={[...many, { id: "new", label: "新的" }]} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        expect(list.scrollTop).toBe(40);
    });

    it("hides the topic when its tick scrolls out of the window", () => {
        const many = ["一", "二", "三", "当前话题", "五", "六", "七"].map((label, index) => ({ id: `t${index}`, label }));
        render(<ChatSessionLocator turns={many} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        const row = screen.getAllByTestId("chat-session-locator-turn")[3];
        Object.defineProperty(list, "offsetTop", { configurable: true, value: 40 });
        Object.defineProperty(list, "clientHeight", { configurable: true, value: 80 });
        Object.defineProperty(list, "offsetParent", { configurable: true, get: () => rail });
        Object.defineProperty(row, "offsetTop", { configurable: true, value: 64 });
        Object.defineProperty(row, "offsetHeight", { configurable: true, value: 8 });
        Object.defineProperty(row, "offsetParent", { configurable: true, get: () => rail });
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(row);
        expect(rail.dataset.currentVisible).toBe("true");
        Object.defineProperty(row, "offsetTop", { configurable: true, value: 200 });
        fireEvent.scroll(list);
        expect(rail.dataset.currentVisible).toBe("false");
        expect(screen.getByTestId("chat-session-locator-card").textContent).toBe("当前话题");
    });

    it("renders nothing when the conversation has no user commands", () => {
        render(<ChatSessionLocator turns={[]} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        expect(screen.queryByTestId("chat-session-locator")).toBeNull();
    });

    it("fills the card with the turn's details: excerpt, produced document, edited files", () => {
        const onDetails = vi.fn((id: string) => (id === "long" ? {
            excerpt: "本轮全部落地并验证完毕。核实结论（不变）。",
            doc: { path: "D:/repo/设计文档.md", name: "设计文档.md" },
            editedFiles: 14,
        } : undefined));
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onDetails={onDetails} onJump={vi.fn()} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[0]);
        const card = screen.getByTestId("chat-session-locator-card");
        expect(card.textContent).toContain("本轮全部落地并验证完毕");
        expect(card.textContent).toContain("设计文档.md");
        expect(screen.getByTestId("chat-session-locator-edited-files").textContent).toContain("14 个文件已修改");
        expect(card.getAttribute("title")).toBe(turns[0].label);
        // A turn without details keeps title only, with no chip row.
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[1]);
        expect(screen.getByTestId("chat-session-locator-card").textContent).not.toContain("已修改");
        expect(onDetails).toHaveBeenCalledWith("short");
    });

    it("renders the excerpt's inline markdown instead of the raw markers", () => {
        const onDetails = vi.fn((id: string) => (id === "long" ? {
            excerpt: "已定位到具体代码行。**根因**: `tools/infer_e2e.py:289` 直接使用",
        } : undefined));
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onDetails={onDetails} onJump={vi.fn()} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[0]);
        const excerpt = screen.getByTestId("chat-session-locator-card").querySelector(".csl-card-excerpt") as HTMLElement;
        expect(excerpt.querySelector("strong")?.textContent).toBe("根因");
        expect(excerpt.querySelector("code")?.textContent).toBe("tools/infer_e2e.py:289");
        expect(excerpt.textContent).not.toContain("**");
        expect(excerpt.textContent).not.toContain("`");
        // A plain excerpt stays plain (no stray wrapper elements).
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[1]);
        const plain = screen.getByTestId("chat-session-locator-card").querySelector(".csl-card-excerpt");
        expect(plain).toBeNull();
    });

    it("toggles the local bookmark from the card and persists it", () => {
        act(() => { resetChatTurnBookmarksForTests(); });
        const onJump = vi.fn();
        render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={onJump} />);
        const rail = screen.getByTestId("chat-session-locator");
        const list = rail.querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[0]);
        fireEvent.click(screen.getByTestId("chat-session-locator-bookmark"));
        expect(screen.getByTestId("chat-session-locator-bookmark").getAttribute("aria-pressed")).toBe("true");
        expect(isChatTurnBookmarked("desktop-user", "long")).toBe(true);
        expect(onJump).not.toHaveBeenCalled();
        expect(rail.className).toContain("is-open");
        expect(JSON.parse(localStorage.getItem("maclaw:chat-turn-bookmarks.v1") || "{}")).toEqual({ "desktop-user|long": expect.any(Number) });
        fireEvent.click(screen.getByTestId("chat-session-locator-bookmark"));
        expect(screen.getByTestId("chat-session-locator-bookmark").getAttribute("aria-pressed")).toBe("false");
        expect(isChatTurnBookmarked("desktop-user", "long")).toBe(false);
        act(() => { resetChatTurnBookmarksForTests(); });
    });

    it("shows the clock line for a timestamped turn", () => {
        const at = new Date();
        at.setHours(11, 56, 0, 0);
        const stamped = [{ id: "long", label: "长命令", timestamp: at.getTime() }];
        render(<ChatSessionLocator turns={stamped} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onJump={vi.fn()} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[0]);
        expect(screen.getByTestId("chat-session-locator-card").textContent).toContain("11:56");
    });

    it("refreshes card details when archive rows arrive while hovering", () => {
        let ready = false;
        const onDetails = vi.fn((id: string) => (ready && id === "short" ? { excerpt: "补充摘要" } : undefined));
        const { rerender } = render(<ChatSessionLocator turns={turns} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onDetails={onDetails} onJump={vi.fn()} />);
        const list = screen.getByTestId("chat-session-locator").querySelector(".chat-session-locator-list") as HTMLElement;
        fireEvent.mouseEnter(list);
        fireEvent.mouseEnter(screen.getAllByTestId("chat-session-locator-turn")[1]);
        expect(screen.getByTestId("chat-session-locator-card").textContent).not.toContain("补充摘要");
        ready = true;
        rerender(<ChatSessionLocator turns={[...turns]} lang="zh-Hans" theme={lightTheme} sessionKey="desktop-user" onDetails={onDetails} onJump={vi.fn()} />);
        expect(screen.getByTestId("chat-session-locator-card").textContent).toContain("补充摘要");
    });
});

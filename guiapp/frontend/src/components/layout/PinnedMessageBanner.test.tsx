import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRef } from "react";
import { PINNED_BANNER_SLIDE_MS, PinnedMessageBanner } from "./PinnedMessageBanner";
import { pinnedPreviewPlacement, readingPanelTopInset, textOverflows } from "./PinnedMessagePreview";
import type { PinnedMessage } from "../ai/usePinnedNotifications";
import { OPEN_GUI_NAV_EVENT } from "../../utils/guiNavLink";

const { browserOpenURL } = vi.hoisted(() => ({
  browserOpenURL: vi.fn(),
}));

vi.mock("../../../wailsjs/runtime", () => ({
  BrowserOpenURL: browserOpenURL,
  EventsOn: vi.fn(() => () => {}),
}));

function pin(overrides: Partial<PinnedMessage> = {}): PinnedMessage {
  return {
    id: "pin-1",
    title: "Hy4 flash 正式发布",
    content: "Agent 任务又快又省！限时免费体验",
    link_url: "https://example.com/launch",
    button_text: "",
    pinned_forever: false,
    display_repeat: "many",
    display_cycle: "",
    display_limit: 0,
    created_at: "2026-11-01T00:00:00Z",
    ...overrides,
  };
}

function anchor(): React.RefObject<HTMLDivElement | null> {
  const ref = createRef<HTMLDivElement | null>();
  return ref;
}

describe("PinnedMessageBanner", () => {
  beforeEach(() => {
    browserOpenURL.mockClear();
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("shows the message with the default CTA label when button_text is empty", () => {
    const { getByText } = render(
      <PinnedMessageBanner messages={[pin()]} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    expect(getByText("Hy4 flash 正式发布")).toBeTruthy();
    expect(getByText("查看详情")).toBeTruthy();
  });

  it("uses the admin-configured button label and opens the link on click", () => {
    render(
      <PinnedMessageBanner
        messages={[pin({ button_text: "立即使用" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    fireEvent.click(screen.getByText("立即使用"));
    expect(browserOpenURL).toHaveBeenCalledWith("https://example.com/launch");
  });

  it("opens a MaClaw feature inside the app and ignores other schemes", () => {
    const seen: string[] = [];
    const onOpen = (event: Event) => {
      seen.push(String((event as CustomEvent<{ id?: string }>).detail?.id || ""));
    };
    window.addEventListener(OPEN_GUI_NAV_EVENT, onOpen);
    const { rerender } = render(
      <PinnedMessageBanner
        messages={[pin({ link_url: "MACLAW://nav/knowledge/" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    fireEvent.click(screen.getByText("查看详情"));
    expect(seen).toEqual(["knowledge"]);
    expect(browserOpenURL).not.toHaveBeenCalled();

    rerender(
      <PinnedMessageBanner
        messages={[pin({ link_url: "javascript:alert(1)", button_text: "打开" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    expect(screen.queryByText("打开")).toBeNull();
    expect(browserOpenURL).not.toHaveBeenCalled();
    window.removeEventListener(OPEN_GUI_NAV_EVENT, onOpen);
  });

  it("hides the CTA when the message carries no link", () => {
    render(
      <PinnedMessageBanner
        messages={[pin({ link_url: "" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    expect(screen.queryByText("查看详情")).toBeNull();
    expect(screen.queryByText("立即使用")).toBeNull();
  });

  it("shows the CTA on a once banner with no link and records the press", async () => {
    vi.useRealTimers();
    const onAcknowledge = vi.fn().mockResolvedValue(undefined);
    render(
      <PinnedMessageBanner
        messages={[pin({ link_url: "", display_repeat: "once" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
        onAcknowledge={onAcknowledge}
      />,
    );
    await act(async () => {
      fireEvent.click(screen.getByText("查看详情"));
    });
    expect(onAcknowledge).toHaveBeenCalledWith("pin-1");
    expect(browserOpenURL).not.toHaveBeenCalled();
  });

  it("opens the link after a successful press, and still opens it when the press fails", async () => {
    vi.useRealTimers();
    const order: string[] = [];
    const onAcknowledge = vi.fn().mockImplementation(async () => {
      order.push("ack");
    });
    browserOpenURL.mockImplementation(() => {
      order.push("open");
    });
    const { rerender } = render(
      <PinnedMessageBanner
        messages={[pin({ display_repeat: "once" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
        onAcknowledge={onAcknowledge}
      />,
    );
    await act(async () => {
      fireEvent.click(screen.getByText("查看详情"));
    });
    expect(order).toEqual(["ack", "open"]);

    order.length = 0;
    onAcknowledge.mockImplementation(async () => {
      order.push("ack");
      throw new Error("disk");
    });
    rerender(
      <PinnedMessageBanner
        messages={[pin({ display_repeat: "once", id: "pin-fail" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
        onAcknowledge={onAcknowledge}
      />,
    );
    await act(async () => {
      fireEvent.click(screen.getByText("查看详情"));
    });
    expect(order).toEqual(["ack", "open"]);
    expect(browserOpenURL).toHaveBeenCalledWith("https://example.com/launch");
  });

  it("counts a check-in press only after the action succeeds", async () => {
    vi.useRealTimers();
    const order: string[] = [];
    let settle: (ok: boolean) => void = () => {};
    const onOpen = (event: Event) => {
      order.push("open");
      const detail = (event as CustomEvent<{ settled?: Promise<boolean> }>).detail;
      detail.settled = new Promise<boolean>((resolve) => { settle = resolve; });
    };
    window.addEventListener(OPEN_GUI_NAV_EVENT, onOpen);
    const onAcknowledge = vi.fn().mockImplementation(async () => {
      order.push("ack");
    });
    const checkin = pin({
      link_url: "maclaw://nav/checkin",
      display_repeat: "once",
      button_text: "签到",
    });
    const { rerender } = render(
      <PinnedMessageBanner
        messages={[checkin]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
        onAcknowledge={onAcknowledge}
      />,
    );
    fireEvent.click(screen.getByText("签到"));
    fireEvent.click(screen.getByText("签到"));
    await act(async () => {
      await Promise.resolve();
    });
    expect(order).toEqual(["open"]);
    expect(onAcknowledge).not.toHaveBeenCalled();

    await act(async () => {
      settle(false);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(order).toEqual(["open"]);
    expect(onAcknowledge).not.toHaveBeenCalled();

    rerender(
      <PinnedMessageBanner
        messages={[pin({ id: "pin-ok", link_url: "maclaw://nav/checkin", display_repeat: "once", button_text: "签到" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
        onAcknowledge={onAcknowledge}
      />,
    );
    fireEvent.click(screen.getByText("签到"));
    await act(async () => {
      settle(true);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(order).toEqual(["open", "open", "ack"]);
    expect(onAcknowledge).toHaveBeenCalledTimes(1);
    expect(onAcknowledge).toHaveBeenCalledWith("pin-ok");
    window.removeEventListener(OPEN_GUI_NAV_EVENT, onOpen);
  });

  it("stores one press when the once button is clicked again before the first press finishes", async () => {
    vi.useRealTimers();
    let release: (() => void) | null = null;
    const onAcknowledge = vi.fn().mockImplementation(
      () => new Promise<void>((resolve) => { release = resolve; }),
    );
    render(
      <PinnedMessageBanner
        messages={[pin({ display_repeat: "once" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
        onAcknowledge={onAcknowledge}
      />,
    );
    fireEvent.click(screen.getByText("查看详情"));
    fireEvent.click(screen.getByText("查看详情"));
    await act(async () => {
      await Promise.resolve();
    });
    expect(onAcknowledge).toHaveBeenCalledTimes(1);
    await act(async () => {
      release?.();
    });
    expect(browserOpenURL).toHaveBeenCalledTimes(1);
  });

  it("pages through the slides with the dots, permanent first", () => {
    const messages = [
      pin({ id: "p-perm", title: "永久置顶", pinned_forever: true }),
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    const { container } = render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    // The permanent pin is the leftmost (first) slide. Dots are the only pager.
    expect(screen.getByText("永久置顶")).toBeTruthy();
    expect(container.querySelector(".mc-pinned-banner__arrow")).toBeNull();
    const dots = Array.from(container.querySelectorAll(".mc-pinned-banner__dot")) as HTMLButtonElement[];
    expect(dots).toHaveLength(3);
    fireEvent.click(dots[1]);
    expect(screen.getByText("第一条")).toBeTruthy();
    fireEvent.click(dots[2]);
    expect(screen.getByText("第二条")).toBeTruthy();
  });

  it("close button dismisses every visible message via onDismiss", () => {
    const onDismiss = vi.fn();
    const onAcknowledge = vi.fn();
    render(
      <PinnedMessageBanner
        messages={[pin(), pin({ id: "pin-2", title: "第二条" })]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={onDismiss}
        onAcknowledge={onAcknowledge}
      />,
    );
    // Hover-only reveal is CSS-driven; the button stays focusable/clickable.
    const close = screen.getByLabelText(/关闭置顶消息/);
    fireEvent.click(close);
    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(onAcknowledge).not.toHaveBeenCalled();
  });

  it("advances left to right every 10 seconds and wraps to the first slide", () => {
    const messages = [
      pin({ id: "p-perm", title: "永久置顶", pinned_forever: true }),
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    expect(screen.getByText("永久置顶")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByText("永久置顶")).toBeTruthy();
  });

  it("pauses the rotation while the pointer is over the card and starts a fresh 10 seconds after it leaves", () => {
    const messages = [
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    const { container } = render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    const banner = container.querySelector(".mc-pinned-banner");
    expect(banner).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1);
    });
    fireEvent.mouseEnter(banner!);
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    fireEvent.mouseLeave(banner!);
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
  });

  it("holds the current slide while the account popover hides the card, then shows it for a fresh 10 seconds", async () => {
    const messages = [
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    const ref = createRef<HTMLDivElement>();
    const { container } = render(
      <div className="sidebar-system-status" data-status-popover-open="false">
        <div ref={ref} />
        <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={ref} onDismiss={() => {}} />
      </div>,
    );
    // The account popover is portaled out of the sidebar, so the row
    // mirrors its open state for the banner.
    const scope = container.querySelector(".sidebar-system-status");
    expect(scope).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1);
    });
    await act(async () => {
      scope!.setAttribute("data-status-popover-open", "true");
    });
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    await act(async () => {
      scope!.setAttribute("data-status-popover-open", "false");
    });
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
  });

  it("resumes a fresh 10 seconds when the pointer leaves the window", () => {
    const messages = [
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    const { container } = render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    const banner = container.querySelector(".mc-pinned-banner");
    expect(banner).toBeTruthy();
    fireEvent.mouseEnter(banner!);
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    fireEvent.mouseLeave(document.documentElement);
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
  });

  it("does not resume while the pointer is still over the card if a document mouseout has no target", () => {
    const messages = [
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    const { container } = render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    const banner = container.querySelector(".mc-pinned-banner");
    expect(banner).toBeTruthy();
    fireEvent.mouseEnter(banner!);
    fireEvent.mouseOut(document, { relatedTarget: null });
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
  });

  it("stays on the slide being read when a new pin is inserted ahead of it", () => {
    const initial = [
      pin({ id: "a", title: "正在看" }),
      pin({ id: "b", title: "下一条" }),
    ];
    const { rerender } = render(
      <PinnedMessageBanner messages={initial} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    expect(screen.getByText("正在看")).toBeTruthy();
    rerender(
      <PinnedMessageBanner
        messages={[pin({ id: "x", title: "新插入" }), ...initial]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    expect(screen.getByText("正在看")).toBeTruthy();
    expect(screen.queryByText("新插入")).toBeNull();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("下一条")).toBeTruthy();
  });

  it("keeps the remaining time when the same slides arrive in a new array", () => {
    const initial = [
      pin({ id: "a", title: "正在看" }),
      pin({ id: "b", title: "下一条" }),
    ];
    const { rerender } = render(
      <PinnedMessageBanner messages={initial} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS - 1000);
    });
    rerender(
      <PinnedMessageBanner
        messages={initial.map((message) => ({ ...message }))}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    act(() => {
      vi.advanceTimersByTime(999);
    });
    expect(screen.getByText("正在看")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByText("下一条")).toBeTruthy();
  });

  it("falls back to the first slide when the current one disappears", () => {
    const initial = [
      pin({ id: "a", title: "第一条" }),
      pin({ id: "b", title: "正在看" }),
      pin({ id: "c", title: "下一条" }),
    ];
    const { rerender } = render(
      <PinnedMessageBanner messages={initial} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("正在看")).toBeTruthy();
    rerender(
      <PinnedMessageBanner
        messages={[initial[0], initial[2]]}
        lang="zh-Hans"
        anchorRef={anchor()}
        onDismiss={() => {}}
      />,
    );
    expect(screen.getByText("第一条")).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("下一条")).toBeTruthy();
  });

  it("holds the slide while a control on the card has focus", () => {
    const messages = [
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    fireEvent.focus(screen.getByText("查看详情"));
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3);
    });
    expect(screen.getByText("第一条")).toBeTruthy();
    fireEvent.blur(screen.getByText("查看详情"));
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
  });

  it("does not keep the clock stopped after a pointer click once the pointer leaves", () => {
    const messages = [
      pin({ id: "p-1", title: "第一条" }),
      pin({ id: "p-2", title: "第二条" }),
    ];
    const { container } = render(
      <PinnedMessageBanner messages={messages} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    const banner = container.querySelector(".mc-pinned-banner");
    const dot = container.querySelector(".mc-pinned-banner__dot");
    expect(banner).toBeTruthy();
    expect(dot).toBeTruthy();
    fireEvent.pointerDown(dot!);
    fireEvent.focus(dot!);
    fireEvent.pointerUp(dot!);
    fireEvent.mouseLeave(banner!);
    act(() => {
      vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS);
    });
    expect(screen.getByText("第二条")).toBeTruthy();
  });

  it("renders nothing without visible messages", () => {
    const { container } = render(
      <PinnedMessageBanner messages={[]} lang="zh-Hans" anchorRef={anchor()} onDismiss={() => {}} />,
    );
    expect(container.querySelector(".mc-pinned-banner")).toBeNull();
  });

  it("repositions when the sidebar shell resizes without any window resize (nav rail collapse)", () => {
    // jsdom has no ResizeObserver; stub it and capture what the card observes.
    const instances: Array<{ observed: Element[]; disconnect: ReturnType<typeof vi.fn>; cb: ResizeObserverCallback }> = [];
    class ResizeObserverStub {
      observed: Element[] = [];
      disconnect = vi.fn(() => { this.observed.length = 0; });
      constructor(cb: ResizeObserverCallback) {
        instances.push({ observed: this.observed, disconnect: this.disconnect, cb });
      }
      observe(el: Element) { this.observed.push(el); }
      unobserve() {}
    }
    vi.stubGlobal("ResizeObserver", ResizeObserverStub);
    // The reposition path is rAF-throttled; stub the frame queue so the test
    // flushes it deterministically.
    const rafQueue: Array<FrameRequestCallback> = [];
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
      rafQueue.push(cb);
      return rafQueue.length;
    });
    vi.stubGlobal("cancelAnimationFrame", vi.fn());

    // Anchor inside the sidebar shell: the row and its `.sidebar` ancestor.
    const shell = document.createElement("div");
    shell.className = "sidebar";
    const row = document.createElement("div");
    shell.appendChild(row);
    document.body.appendChild(shell);
    let rect = { left: 200, top: 800, width: 428, height: 36 };
    row.getBoundingClientRect = (() => ({
      x: rect.left, y: rect.top, left: rect.left, top: rect.top,
      width: rect.width, height: rect.height,
      right: rect.left + rect.width, bottom: rect.top + rect.height,
      toJSON: () => ({}),
    })) as () => DOMRect;
    const ref = { current: row } as React.RefObject<HTMLDivElement>;

    try {
      const { container, unmount } = render(
        <PinnedMessageBanner messages={[pin()]} lang="zh-Hans" anchorRef={ref} onDismiss={() => {}} />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      expect(banner).toBeTruthy();
      expect(banner.style.left).toBe("200px");
      expect(banner.style.width).toBe("428px");

      // The card watches both the row and the shell that carries it.
      expect(instances).toHaveLength(1);
      expect(instances[0].observed).toContain(row);
      expect(instances[0].observed).toContain(shell);

      // Collapsing the nav rail moves the row without a window resize event.
      rect = { left: 88, top: 800, width: 316, height: 36 };
      act(() => { instances[0].cb([], {} as ResizeObserver); });
      act(() => { rafQueue.splice(0).forEach((cb) => cb(0)); });
      expect(banner.style.left).toBe("88px");
      expect(banner.style.width).toBe("316px");

      // A display:none anchor (≤900px bucket keeps the pane mounted but
      // CSS-hides it) reports an all-zero rect: the card parks (data-open
      // false) instead of pinning a degenerate position.
      rect = { left: 0, top: 0, width: 0, height: 0 };
      act(() => { instances[0].cb([], {} as ResizeObserver); });
      act(() => { rafQueue.splice(0).forEach((cb) => cb(0)); });
      expect(banner.getAttribute("data-open")).toBe("false");

      unmount();
      expect(instances[0].disconnect).toHaveBeenCalled();
    } finally {
      shell.remove();
      vi.unstubAllGlobals();
    }
  });

  it("divides the anchor rect by the ui scale before positioning the card", () => {
    const layer = document.createElement("div");
    layer.className = "app-scale-layer";
    layer.style.setProperty("--ui-scale", "2");
    const row = document.createElement("div");
    document.body.append(layer, row);
    row.getBoundingClientRect = () => ({
      x: 200, y: 800, left: 200, top: 800, width: 428, height: 36,
      right: 628, bottom: 836, toJSON() { return {}; },
    }) as DOMRect;
    const widthDesc = Object.getOwnPropertyDescriptor(window, "innerWidth");
    const heightDesc = Object.getOwnPropertyDescriptor(window, "innerHeight");
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1400 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 900 });
    try {
      const { container } = render(
        <PinnedMessageBanner messages={[pin()]} lang="zh-Hans" anchorRef={{ current: row }} onDismiss={() => {}} />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      expect(banner.style.left).toBe("100px");
      expect(banner.style.width).toBe("214px");
      // (900 - 800) / 2 + 8. The gap stays 8 CSS px, so it scales with the row.
      expect(banner.style.bottom).toBe("58px");
    } finally {
      if (widthDesc) Object.defineProperty(window, "innerWidth", widthDesc);
      if (heightDesc) Object.defineProperty(window, "innerHeight", heightDesc);
      layer.remove();
      row.remove();
    }
  });

  it("keeps the card as-is when the title and the body both fit", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner messages={[pin()]} lang="zh-Hans" anchorRef={mounted.ref} onDismiss={() => {}} />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      fireEvent.mouseEnter(banner);
      expect(banner.getAttribute("data-truncated")).toBe("false");
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
    } finally {
      mounted.row.remove();
    }
  });

  it("shows the full markdown notice when the body is cut off", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({
            title: "码卡龙8.5发布",
            content: [
              "前半已经能看见。",
              "",
              "后半还有 **加粗** 和 [版本说明](https://example.com/notes)。",
              "",
              "- 第一项",
              "- 第二项",
              "",
              "附图 ![示意图](https://example.com/a.png)",
              "",
              "坏链接 [点我](javascript:alert(1))",
              "",
              "标签 <script>alert(1)</script>",
            ].join("\n"),
          })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      const body = container.querySelector(".mc-pinned-banner__content") as HTMLElement;
      setBox(body, "y", 160, 36);
      fireEvent.mouseEnter(banner);

      const preview = screen.getByTestId("pinned-message-preview");
      expect(banner.contains(preview)).toBe(true);
      expect(preview.getAttribute("data-side")).toBe("above");
      expect(preview.getAttribute("aria-label")).toBe("完整通知");
      expect(banner.getAttribute("data-truncated")).toBe("true");
      expect(preview.querySelector(".mc-pinned-banner__preview-title")?.textContent).toBe("码卡龙8.5发布");
      expect(preview.querySelector("strong")?.textContent).toBe("加粗");
      expect(preview.querySelectorAll("li").length).toBe(2);
      expect(preview.querySelector("img")).toBeNull();
      expect(preview.textContent).toContain("示意图");
      expect(preview.querySelector("script")).toBeNull();
      expect(preview.querySelector("a[href^='javascript']")).toBeNull();
      expect(preview.textContent).toContain("点我");

      fireEvent.click(preview.querySelector("a") as HTMLAnchorElement);
      expect(browserOpenURL).toHaveBeenCalledWith("https://example.com/notes");

      fireEvent.mouseLeave(banner, { relatedTarget: preview });
      expect(screen.getByTestId("pinned-message-preview")).toBeTruthy();
      fireEvent.mouseLeave(banner);
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
    } finally {
      mounted.row.remove();
    }
  });

  it("shows the full title when only the title is cut off", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ title: "码卡龙8.5发布，新功能多多，这条标题在窄卡片里放不下", content: "" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      const title = container.querySelector(".mc-pinned-banner__title-text") as HTMLElement;
      setBox(title, "x", 480, 120);
      fireEvent.mouseEnter(banner);
      const preview = screen.getByTestId("pinned-message-preview");
      expect(preview.querySelector(".mc-pinned-banner__preview-title")?.textContent).toContain("这条标题在窄卡片里放不下");
      expect(preview.querySelector(".notification-markdown-content")).toBeNull();
    } finally {
      mounted.row.remove();
    }
  });

  it("opens the full notice from the keyboard when the body is cut off", () => {
    const mounted = mountAnchor();
    try {
      render(
        <PinnedMessageBanner
          messages={[pin({ id: "p-1", title: "第一条", content: "被裁掉的后半段，需要在浮层里读完。" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = document.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      const body = document.querySelector(".mc-pinned-banner__content") as HTMLElement;
      setBox(body, "y", 90, 30);
      const button = screen.getByText("查看详情");
      fireEvent.focus(button);
      const preview = screen.getByTestId("pinned-message-preview");
      expect(preview.textContent).toContain("被裁掉的后半段");
      expect(preview.getAttribute("tabindex")).toBe("0");
      // The notice follows the button, so the next Tab reaches its links.
      expect(button.compareDocumentPosition(preview) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    } finally {
      mounted.row.remove();
    }
  });

  it("hides the full notice on Escape, holds the slide, and shows it again on the next entry", () => {
    const mounted = mountAnchor();
    const seen: string[] = [];
    const onWindow = (event: KeyboardEvent) => { seen.push(event.key); };
    window.addEventListener("keydown", onWindow);
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[
            pin({ id: "p-1", title: "第一条", content: "被裁掉的后半段，需要在浮层里读完。" }),
            pin({ id: "p-2", title: "第二条", content: "第二条也被裁掉，换过去仍要能读完。" }),
          ]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      fireEvent.mouseEnter(banner);
      expect(screen.getByTestId("pinned-message-preview").textContent).toContain("被裁掉的后半段");

      fireEvent.keyDown(banner, { key: "Escape" });
      expect(seen).toEqual([]);
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
      act(() => { vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3); });
      expect(screen.getByText("第一条")).toBeTruthy();

      fireEvent.click(screen.getByRole("tab", { name: "第二条" }));
      expect(screen.getByTestId("pinned-message-preview").textContent).toContain("第二条也被裁掉");

      fireEvent.click(screen.getByRole("tab", { name: "第一条" }));
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
      fireEvent.mouseLeave(banner);
      fireEvent.mouseEnter(banner);
      expect(screen.getByTestId("pinned-message-preview").textContent).toContain("被裁掉的后半段");
    } finally {
      window.removeEventListener("keydown", onWindow);
      mounted.row.remove();
    }
  });

  it("returns focus to the action button when Escape is pressed inside the full notice", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[
            pin({ id: "p-1", title: "第一条", content: "被裁掉的后半段，需要在浮层里读完。" }),
            pin({ id: "p-2", title: "第二条", content: "下一条正文。" }),
          ]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      const button = screen.getByText("查看详情");
      fireEvent.focus(button);
      const preview = screen.getByTestId("pinned-message-preview");
      act(() => { preview.focus(); });
      fireEvent.keyDown(preview, { key: "Escape" });
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
      // The card is not a tab stop. Focus lands on the button that stays.
      expect(banner.hasAttribute("tabindex")).toBe(false);
      expect(document.activeElement).toBe(button);
      act(() => { vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3); });
      expect(screen.getByText("第一条")).toBeTruthy();
      fireEvent.blur(button);
      act(() => { vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS); });
      expect(screen.getByText("第二条")).toBeTruthy();
    } finally {
      mounted.row.remove();
    }
  });

  it("returns focus to the slide dot when the notice has no action button", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ link_url: "", title: "码卡龙8.5发布，新功能多多，这条标题在窄卡片里放不下", content: "" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      setBox(container.querySelector(".mc-pinned-banner__title-text") as HTMLElement, "x", 480, 120);
      const dot = screen.getByRole("tab", { name: "码卡龙8.5发布，新功能多多，这条标题在窄卡片里放不下" });
      fireEvent.focus(dot);
      const preview = screen.getByTestId("pinned-message-preview");
      act(() => { preview.focus(); });
      fireEvent.keyDown(preview, { key: "Escape" });
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
      expect(document.activeElement).toBe(dot);
      expect(document.activeElement).not.toBe(screen.getByLabelText(/关闭置顶消息/));
    } finally {
      mounted.row.remove();
    }
  });

  it("closes the full notice on Escape while focus stays in the composer", () => {
    const mounted = mountAnchor();
    const field = document.createElement("input");
    document.body.appendChild(field);
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[
            pin({ id: "p-1", title: "第一条", content: "被裁掉的后半段，需要在浮层里读完。" }),
            pin({ id: "p-2", title: "第二条", content: "下一条正文。" }),
          ]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      field.focus();
      fireEvent.mouseEnter(banner);
      expect(screen.getByTestId("pinned-message-preview")).toBeTruthy();
      fireEvent.keyDown(field, { key: "Escape" });
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
      expect(document.activeElement).toBe(field);
      act(() => { vi.advanceTimersByTime(PINNED_BANNER_SLIDE_MS * 3); });
      expect(screen.getByText("第一条")).toBeTruthy();
    } finally {
      field.remove();
      mounted.row.remove();
    }
  });

  it("leaves the full notice open when Escape belongs to a dialog", () => {
    const mounted = mountAnchor();
    const dialog = document.createElement("div");
    dialog.setAttribute("role", "dialog");
    const dialogButton = document.createElement("button");
    dialog.appendChild(dialogButton);
    document.body.appendChild(dialog);
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ content: "被裁掉的后半段，需要在浮层里读完。" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      fireEvent.mouseEnter(banner);
      dialogButton.focus();
      fireEvent.keyDown(dialogButton, { key: "Escape" });
      expect(screen.getByTestId("pinned-message-preview")).toBeTruthy();
    } finally {
      dialog.remove();
      mounted.row.remove();
    }
  });

  it("keeps the clamped card when the strip above it cannot show one line", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ content: "被裁掉的后半段，需要在浮层里读完。" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      banner.getBoundingClientRect = () => ({
        x: 16, y: 40, left: 16, top: 40, width: 280, height: 120,
        right: 296, bottom: 160, toJSON() { return {}; },
      }) as DOMRect;
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      fireEvent.mouseEnter(banner);
      expect(banner.getAttribute("data-truncated")).toBe("true");
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
    } finally {
      mounted.row.remove();
    }
  });

  it("opens upward when one line still fits above the card", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ content: "被裁掉的后半段，需要在浮层里读完。" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      banner.getBoundingClientRect = () => ({
        x: 16, y: 80, left: 16, top: 80, width: 280, height: 120,
        right: 296, bottom: 200, toJSON() { return {}; },
      }) as DOMRect;
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      fireEvent.mouseEnter(banner);
      const preview = screen.getByTestId("pinned-message-preview");
      expect(preview.getAttribute("data-side")).toBe("above");
      const card = preview.querySelector(".mc-pinned-banner__preview-card") as HTMLElement;
      expect(card.style.maxHeight).toBe("60px");
    } finally {
      mounted.row.remove();
    }
  });

  it("keeps the clamped card when the drag strip covers that one-line gap", () => {
    const mounted = mountAnchor();
    const strip = document.createElement("div");
    strip.className = "mc-sidebar-drag-strip";
    strip.getBoundingClientRect = () => ({
      x: 0, y: 0, left: 0, top: 0, width: 320, height: 40,
      right: 320, bottom: 40, toJSON() { return {}; },
    }) as DOMRect;
    document.body.appendChild(strip);
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ content: "被裁掉的后半段，需要在浮层里读完。" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      banner.getBoundingClientRect = () => ({
        x: 16, y: 80, left: 16, top: 80, width: 280, height: 120,
        right: 296, bottom: 200, toJSON() { return {}; },
      }) as DOMRect;
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      fireEvent.mouseEnter(banner);
      expect(screen.queryByTestId("pinned-message-preview")).toBeNull();
    } finally {
      strip.remove();
      mounted.row.remove();
    }
  });

  it("starts the reading panel at the top of each slide", () => {
    const mounted = mountAnchor();
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[
            pin({ id: "p-1", title: "第一条", content: "第一段很长，读到后面再换页。" }),
            pin({ id: "p-2", title: "第二条", content: "第二段从头读。" }),
          ]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      setBox(container.querySelector(".mc-pinned-banner__content") as HTMLElement, "y", 90, 30);
      fireEvent.mouseEnter(banner);
      const card = screen.getByTestId("pinned-message-preview").querySelector(".mc-pinned-banner__preview-card") as HTMLElement;
      card.scrollTop = 48;
      expect(card.scrollTop).toBe(48);
      fireEvent.click(screen.getByRole("tab", { name: "第二条" }));
      const next = screen.getByTestId("pinned-message-preview").querySelector(".mc-pinned-banner__preview-card") as HTMLElement;
      expect(next).not.toBe(card);
      expect(next.scrollTop).toBe(0);
    } finally {
      mounted.row.remove();
    }
  });

  it("marks the card truncated when a font finishes loading after the first measure", () => {
    const mounted = mountAnchor();
    const listeners = new Set<() => void>();
    const previous = Object.getOwnPropertyDescriptor(document, "fonts");
    Object.defineProperty(document, "fonts", {
      configurable: true,
      value: {
        addEventListener: (_name: string, cb: () => void) => { listeners.add(cb); },
        removeEventListener: (_name: string, cb: () => void) => { listeners.delete(cb); },
        // Left pending so only loadingdone remeasures. A resolved ready
        // would set state from a microtask outside act.
        ready: new Promise(() => {}),
      },
    });
    try {
      const { container } = render(
        <PinnedMessageBanner
          messages={[pin({ content: "字体变宽之后这一行会超出两行。" })]}
          lang="zh-Hans"
          anchorRef={mounted.ref}
          onDismiss={() => {}}
        />,
      );
      const banner = container.querySelector(".mc-pinned-banner") as HTMLElement;
      stubBannerRect(banner);
      const body = container.querySelector(".mc-pinned-banner__content") as HTMLElement;
      expect(banner.getAttribute("data-truncated")).toBe("false");
      setBox(body, "y", 160, 36);
      act(() => { listeners.forEach((cb) => cb()); });
      expect(banner.getAttribute("data-truncated")).toBe("true");
    } finally {
      if (previous) Object.defineProperty(document, "fonts", previous);
      else delete (document as { fonts?: unknown }).fonts;
      mounted.row.remove();
    }
  });
});

function mountAnchor(): { ref: React.RefObject<HTMLDivElement | null>; row: HTMLDivElement } {
  const row = document.createElement("div");
  document.body.appendChild(row);
  row.getBoundingClientRect = () => ({
    x: 16, y: 700, left: 16, top: 700, width: 280, height: 36,
    right: 296, bottom: 736, toJSON() { return {}; },
  }) as DOMRect;
  return { ref: { current: row }, row };
}

function stubBannerRect(banner: HTMLElement) {
  banner.getBoundingClientRect = () => ({
    x: 16, y: 620, left: 16, top: 620, width: 280, height: 116,
    right: 296, bottom: 736, toJSON() { return {}; },
  }) as DOMRect;
}

function setBox(el: HTMLElement, axis: "x" | "y", scroll: number, client: number) {
  if (axis === "y") {
    Object.defineProperty(el, "scrollHeight", { configurable: true, value: scroll });
    Object.defineProperty(el, "clientHeight", { configurable: true, value: client });
    return;
  }
  Object.defineProperty(el, "scrollWidth", { configurable: true, value: scroll });
  Object.defineProperty(el, "clientWidth", { configurable: true, value: client });
}

describe("pinnedPreviewPlacement", () => {
  it("treats a one pixel slack as still fitting", () => {
    const el = document.createElement("div");
    Object.defineProperty(el, "scrollHeight", { configurable: true, value: 21 });
    Object.defineProperty(el, "clientHeight", { configurable: true, value: 20 });
    Object.defineProperty(el, "scrollWidth", { configurable: true, value: 20 });
    Object.defineProperty(el, "clientWidth", { configurable: true, value: 20 });
    expect(textOverflows(el)).toBe(false);
    expect(textOverflows(null)).toBe(false);
    Object.defineProperty(el, "scrollHeight", { configurable: true, value: 40 });
    expect(textOverflows(el)).toBe(true);
  });

  it("grows upward when the list above the card has room", () => {
    const place = pinnedPreviewPlacement({ top: 700 });
    expect(place.side).toBe("above");
    expect(place.maxHeight).toBe(440);
  });

  it("stays above the card when only one line fits in the strip", () => {
    // (80-12)-8 = 60. The old 72px switch stepped beside the card, into the
    // sidebar shell's overflow clip, and the notice never painted.
    const place = pinnedPreviewPlacement({ top: 80 });
    expect(place.side).toBe("above");
    expect(place.maxHeight).toBe(60);
  });

  it("stays above the card when the strip is empty", () => {
    const place = pinnedPreviewPlacement({ top: 20 });
    expect(place.side).toBe("above");
    expect(place.maxHeight).toBe(0);
  });

  it("converts visual pixels back through the ui scale", () => {
    const place = pinnedPreviewPlacement({ top: 800 }, 2);
    expect(place.side).toBe("above");
    expect(place.maxHeight).toBe(386);
  });

  it("stays below a top obstacle taller than the 12px margin", () => {
    // (800-20)/2 - 8. A flat 12px margin would be 386 and tuck under the strip.
    const place = pinnedPreviewPlacement({ top: 800 }, 2, 20);
    expect(place.side).toBe("above");
    expect(place.maxHeight).toBe(382);
  });

  it("starts the panel below the drag strip and the sidebar shell", () => {
    expect(readingPanelTopInset()).toBe(12);
    const strip = document.createElement("div");
    strip.className = "mc-sidebar-drag-strip";
    strip.getBoundingClientRect = () => ({
      x: 0, y: 0, left: 0, top: 0, width: 320, height: 10,
      right: 320, bottom: 10, toJSON() { return {}; },
    }) as DOMRect;
    const shell = document.createElement("div");
    shell.className = "mc-sidebar-shell";
    shell.getBoundingClientRect = () => ({
      x: 0, y: 28, left: 0, top: 28, width: 320, height: 600,
      right: 320, bottom: 628, toJSON() { return {}; },
    }) as DOMRect;
    document.body.append(strip, shell);
    try {
      expect(readingPanelTopInset()).toBe(28);
    } finally {
      strip.remove();
      shell.remove();
    }
  });

  it("does not grow taller than the strip above the card", () => {
    const place = pinnedPreviewPlacement({ top: 40 });
    expect(place.side).toBe("above");
    expect(place.maxHeight).toBe(20);
  });
});

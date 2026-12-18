import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { usePinnedNotifications } from "./usePinnedNotifications";

const { eventHandlers } = vi.hoisted(() => ({
  eventHandlers: new Map<string, Array<(payload?: any) => void>>(),
}));

vi.mock("../../../wailsjs/runtime", () => ({
  EventsOn: vi.fn((event: string, handler: (payload?: any) => void) => {
    const handlers = eventHandlers.get(event) || [];
    handlers.push(handler);
    eventHandlers.set(event, handlers);
    return () =>
      eventHandlers.set(
        event,
        (eventHandlers.get(event) || []).filter((item) => item !== handler)
      );
  }),
  EventsOff: vi.fn((event: string) => eventHandlers.delete(event)),
}));

const permanentPin = {
  id: "pin-permanent",
  title: "Hy4 flash 正式发布",
  content: "Agent 任务又快又省！",
  link_url: "https://example.com/launch",
  button_text: "立即使用",
  pinned_forever: true,
  created_at: "2026-11-01T00:00:00Z",
};

const regularPin = {
  id: "pin-1",
  title: "优化 hubcenter 服务器 CPU 占用",
  content: "已完成",
  link_url: "",
  button_text: "查看详情",
  pinned_forever: false,
  created_at: "2026-11-02T00:00:00Z",
};

function emitPinned(payload: unknown): void {
  for (const handler of eventHandlers.get("notification:pinned") || []) {
    handler(payload);
  }
}

describe("usePinnedNotifications", () => {
  beforeEach(() => {
    eventHandlers.clear();
    (window as any).go = {
      main: {
        App: {
          GetPinnedNotifications: vi.fn().mockResolvedValue([]),
          GetPinnedBannerAcks: vi.fn().mockResolvedValue([]),
          AckPinnedBanner: vi.fn().mockResolvedValue(undefined),
        },
      },
    };
  });

  it("seeds the list from the backend cache and follows notification:pinned", async () => {
    (window as any).go.main.App.GetPinnedNotifications =
      vi.fn().mockResolvedValue([permanentPin, regularPin]);
    const { result } = renderHook(() => usePinnedNotifications());

    await waitFor(() =>
      expect((window as any).go.main.App.GetPinnedNotifications).toHaveBeenCalled()
    );
    await waitFor(() => expect(result.current.messages).toHaveLength(2));

    act(() => {
      emitPinned([permanentPin]);
    });
    expect(result.current.messages).toHaveLength(1);
    expect(result.current.messages[0].id).toBe("pin-permanent");
    expect(result.current.visibleMessages).toHaveLength(1);
  });

  it("dismissAll hides the visible messages for the session, new ids still pop", async () => {
    const { result } = renderHook(() => usePinnedNotifications());
    await waitFor(() =>
      expect((window as any).go.main.App.GetPinnedNotifications).toHaveBeenCalled()
    );

    act(() => {
      emitPinned([permanentPin, regularPin]);
    });
    expect(result.current.visibleMessages).toHaveLength(2);

    act(() => {
      result.current.dismissAll();
    });
    expect(result.current.visibleMessages).toHaveLength(0);

    // A pinned message published later carries a fresh id, so it must
    // still surface even though the banner was closed this session.
    const freshPin = { ...regularPin, id: "pin-2-new", title: "新消息" };
    act(() => {
      emitPinned([permanentPin, regularPin, freshPin]);
    });
    expect(result.current.messages).toHaveLength(3);
    expect(result.current.visibleMessages.map((m) => m.id)).toEqual(["pin-2-new"]);
  });

  it("keeps dismissal across remounts (session scope, not hook scope)", async () => {
    const first = renderHook(() => usePinnedNotifications());
    await waitFor(() =>
      expect((window as any).go.main.App.GetPinnedNotifications).toHaveBeenCalled()
    );
    act(() => {
      emitPinned([permanentPin]);
    });
    act(() => {
      first.result.current.dismissAll();
    });
    expect(first.result.current.visibleMessages).toHaveLength(0);
    first.unmount();

    const second = renderHook(() => usePinnedNotifications());
    await waitFor(() =>
      expect((window as any).go.main.App.GetPinnedNotifications).toHaveBeenCalled()
    );
    // The cache still holds the message; the dismissal set hides it.
    act(() => {
      emitPinned([permanentPin]);
    });
    expect(second.result.current.messages).toHaveLength(1);
    expect(second.result.current.visibleMessages).toHaveLength(0);
  });

  it("a stale binding resolution never overwrites an event that already landed", async () => {
    // The cache was populated with the pin before the frontend mounted; while
    // the binding read is still in flight, a revoke clears the list. The late
    // binding result (still holding the revoked row) must not resurrect it.
    let resolveBinding: ((value: unknown) => void) | null = null;
    (window as any).go.main.App.GetPinnedNotifications = vi.fn().mockImplementation(
      () => new Promise((resolve) => { resolveBinding = resolve; }),
    );
    const { result } = renderHook(() => usePinnedNotifications());

    act(() => {
      emitPinned([]);
    });
    expect(result.current.messages).toHaveLength(0);

    await act(async () => {
      resolveBinding?.([permanentPin]);
      // Flush the promise chain the .then handler runs on.
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(result.current.messages).toHaveLength(0);
  });

  it("parses the exact production payload shape (captured 2026-11-20)", async () => {
    // This is the verbatim GET /api/v1/notifications/pinned response captured
    // with real machine credentials against the production hub. If the Hub
    // renames a field, this test fails before the banner goes silently blank.
    (window as any).go.main.App.GetPinnedNotifications =
      vi.fn().mockResolvedValue([
        {
          id: "232dde0a-46a5-4694-b725-342b9ed8d259",
          title: "欢迎使用码卡龙8",
          content: "全新码卡龙8,为个人及企业提供完整功能，目前全网功能最全的agent平台。",
          category: "system_announcement",
          priority: "normal",
          is_read: false,
          created_at: "2026-11-19T22:34:06Z",
          pinned: true,
          pinned_forever: true,
          link_url: "https://www.maclaw.top",
          button_text: "访问官网",
          source: "hubcenter",
          source_id: "4e6fbb4d-0960-4636-a0f8-a553ef9a78e0",
        },
      ]);
    const { result } = renderHook(() => usePinnedNotifications());
    await waitFor(() =>
      expect((window as any).go.main.App.GetPinnedNotifications).toHaveBeenCalled()
    );
    await waitFor(() => expect(result.current.messages).toHaveLength(1));
    const m = result.current.messages[0];
    expect(m.title).toBe("欢迎使用码卡龙8");
    expect(m.link_url).toBe("https://www.maclaw.top");
    expect(m.button_text).toBe("访问官网");
    expect(m.pinned_forever).toBe(true);
    expect(m.display_repeat).toBe("many");
    expect(m.display_cycle).toBe("");
    expect(m.display_limit).toBe(0);
    expect(result.current.visibleMessages).toHaveLength(1);
  });

  it("hides a pressed once banner for its period and leaves many and legacy pins up", async () => {
    const twoDaysAgo = new Date();
    twoDaysAgo.setDate(twoDaysAgo.getDate() - 2);
    (window as any).go.main.App.GetPinnedBannerAcks = vi.fn().mockResolvedValue([
      { notification_id: "once-forever", clicked_at: new Date().toISOString() },
      { notification_id: "once-day", clicked_at: new Date().toISOString() },
      { notification_id: "once-day-old", clicked_at: twoDaysAgo.toISOString() },
      { notification_id: "many-day", clicked_at: new Date().toISOString() },
    ]);
    const { result } = renderHook(() => usePinnedNotifications());
    act(() => {
      emitPinned([
        { id: "legacy-pin", title: "旧", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "" },
        { id: "once-forever", title: "永久一次", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "" },
        { id: "once-day", title: "今日", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "day" },
        { id: "once-day-old", title: "前日", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "day" },
        { id: "many-day", title: "多次", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "many", display_cycle: "day" },
      ]);
    });
    await waitFor(() => {
      const ids = result.current.visibleMessages.map((message) => message.id);
      expect(ids).toContain("once-day-old");
      expect(ids).not.toContain("once-forever");
    });
    const ids = result.current.visibleMessages.map((message) => message.id);
    expect(ids).toEqual(["legacy-pin", "once-day-old", "many-day"]);
  });

  it("records a once press and leaves a legacy many banner up", async () => {
    const { result } = renderHook(() => usePinnedNotifications());
    act(() => {
      emitPinned([
        { id: "ack-once", title: "一次", content: "", link_url: "https://example.com", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "" },
        { id: "ack-many", title: "多次", content: "", link_url: "https://example.com", button_text: "", pinned_forever: false, created_at: "", display_repeat: "many", display_cycle: "week" },
      ]);
    });
    await waitFor(() => expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["ack-once", "ack-many"]));
    await act(async () => {
      await result.current.acknowledge("ack-many");
      await result.current.acknowledge("ack-once");
    });
    expect((window as any).go.main.App.AckPinnedBanner).toHaveBeenCalledTimes(1);
    expect((window as any).go.main.App.AckPinnedBanner).toHaveBeenCalledWith("ack-once", "");
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["ack-many"]);
  });

  it("hides a many banner after the set number of presses", async () => {
    const { result } = renderHook(() => usePinnedNotifications());
    act(() => {
      emitPinned([
        { id: "counted", title: "两次", content: "", link_url: "https://example.com", button_text: "", pinned_forever: false, created_at: "", display_repeat: "many", display_cycle: "day", display_limit: 2 },
      ]);
    });
    await waitFor(() => expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["counted"]));
    await act(async () => {
      await result.current.acknowledge("counted");
    });
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["counted"]);
    await act(async () => {
      await result.current.acknowledge("counted");
    });
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual([]);
    expect((window as any).go.main.App.AckPinnedBanner).toHaveBeenCalledTimes(2);
  });

  it("hides a daily once banner clicked after the calendar day changed", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 10, 30, 23, 0, 0));
    try {
      const { result } = renderHook(() => usePinnedNotifications());
      act(() => {
        emitPinned([
          { id: "overnight", title: "每天一次", content: "", link_url: "https://example.com", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "day" },
        ]);
      });
      await waitFor(() => expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["overnight"]));
      vi.setSystemTime(new Date(2026, 11, 1, 0, 30, 0));
      await act(async () => {
        await result.current.acknowledge("overnight");
      });
      expect(result.current.visibleMessages.map((message) => message.id)).toEqual([]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps a once banner hidden until the press record arrives, then shows it", async () => {
    let resolveAcks: ((value: unknown) => void) | null = null;
    (window as any).go.main.App.GetPinnedBannerAcks = vi.fn().mockImplementation(
      () => new Promise((resolve) => { resolveAcks = resolve; }),
    );
    const { result } = renderHook(() => usePinnedNotifications());
    act(() => {
      emitPinned([
        { id: "wait-once", title: "一次", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "" },
        { id: "wait-many", title: "多次", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "many", display_cycle: "" },
      ]);
    });
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["wait-many"]);
    await act(async () => {
      resolveAcks?.([]);
      await Promise.resolve();
    });
    await waitFor(() => expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["wait-once", "wait-many"]));
  });

  it("shows a once banner when the press record cannot be read", async () => {
    (window as any).go.main.App.GetPinnedBannerAcks = vi.fn().mockRejectedValue(new Error("disk"));
    const { result } = renderHook(() => usePinnedNotifications());
    act(() => {
      emitPinned([
        { id: "fail-open-once", title: "一次", content: "", link_url: "", button_text: "", pinned_forever: false, created_at: "", display_repeat: "once", display_cycle: "month" },
      ]);
    });
    await waitFor(() => expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["fail-open-once"]));
  });

  it("bounds the session dismissal set", async () => {
    const { result } = renderHook(() => usePinnedNotifications());
    await waitFor(() =>
      expect((window as any).go.main.App.GetPinnedNotifications).toHaveBeenCalled()
    );
    const ids = Array.from({ length: 520 }, (_, index) => `pin-bounded-${index}`);
    act(() => {
      emitPinned(ids.map((id) => ({ ...regularPin, id })));
    });
    expect(result.current.visibleMessages).toHaveLength(520);
    act(() => {
      result.current.dismissAll();
    });
    // Only the most recent 512 dismissals stay hidden; the 8 oldest ids
    // fall out of the bounded set instead of living for the whole process.
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual(ids.slice(0, 8));
    act(() => {
      emitPinned([{ ...regularPin, id: ids[0] }, { ...regularPin, id: ids[519] }]);
    });
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual([ids[0]]);
  });
});

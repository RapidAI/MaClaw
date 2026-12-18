// @vitest-environment jsdom
import { act, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

const figureDataURL = vi.hoisted(() => vi.fn());

vi.mock("../../../wailsjs/go/main/App", () => ({
  FileCompanionFigureDataURL: (...args: unknown[]) => figureDataURL(...args),
  FetchFileCompanionShareFigure: vi.fn().mockResolvedValue(""),
}));

import { CompanionFigureStrip } from "./CompanionFigureStrip";

afterEach(() => {
  vi.restoreAllMocks();
  figureDataURL.mockReset();
});

describe("CompanionFigureStrip retry timer", () => {
  it("clears the delayed retry timer when the strip unmounts", async () => {
    figureDataURL.mockResolvedValue("");
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");
    const clearTimeoutSpy = vi.spyOn(window, "clearTimeout");
    const { unmount } = render(
      <CompanionFigureStrip
        figures={[{ label: "图1", caption: "示意图", path: "figures/missing.png" }]}
        messageId="m1"
      />,
    );
    await waitFor(() => {
      expect(setTimeoutSpy.mock.calls.some((call) => call[1] === 15000)).toBe(true);
    });
    const retryIndex = setTimeoutSpy.mock.calls.findIndex((call) => call[1] === 15000);
    const retryId = setTimeoutSpy.mock.results[retryIndex]?.value;
    unmount();
    expect(clearTimeoutSpy).toHaveBeenCalledWith(retryId);
  });

  it("keeps a pending retry timer when the figures prop changes", async () => {
    figureDataURL.mockResolvedValue("");
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");
    const clearTimeoutSpy = vi.spyOn(window, "clearTimeout");
    const figure = { label: "图1", caption: "示意图", path: "figures/missing-prop.png" };
    const { rerender, unmount } = render(
      <CompanionFigureStrip figures={[figure]} messageId="m2" />,
    );
    await waitFor(() => {
      expect(setTimeoutSpy.mock.calls.some((call) => call[1] === 15000)).toBe(true);
    });
    const retryIndex = setTimeoutSpy.mock.calls.findIndex((call) => call[1] === 15000);
    const retryId = setTimeoutSpy.mock.results[retryIndex]?.value;
    clearTimeoutSpy.mockClear();
    rerender(<CompanionFigureStrip figures={[figure]} messageId="m2" />);
    expect(clearTimeoutSpy).not.toHaveBeenCalledWith(retryId);
    unmount();
    expect(clearTimeoutSpy).toHaveBeenCalledWith(retryId);
  });

  it("refetches the figure after the retry delay while still mounted", async () => {
    vi.useFakeTimers();
    const flush = async () => {
      for (let i = 0; i < 8; i += 1) await Promise.resolve();
    };
    try {
      figureDataURL.mockResolvedValueOnce("").mockResolvedValueOnce("data:image/png;base64,AAA");
      const { unmount } = render(
        <CompanionFigureStrip
          figures={[{ label: "图1", caption: "示意图", path: "figures/retry-later.png" }]}
          messageId="m3"
        />,
      );
      await act(async () => { await flush(); });
      expect(figureDataURL).toHaveBeenCalledTimes(1);
      await act(async () => {
        vi.advanceTimersByTime(15000);
        await flush();
      });
      expect(figureDataURL).toHaveBeenCalledTimes(2);
      unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it("stops retrying after the retry cap", async () => {
    vi.useFakeTimers();
    const flush = async () => {
      for (let i = 0; i < 8; i += 1) await Promise.resolve();
    };
    try {
      figureDataURL.mockResolvedValue("");
      const { unmount } = render(
        <CompanionFigureStrip
          figures={[{ label: "图1", caption: "示意图", path: "figures/never.png" }]}
          messageId="m4"
        />,
      );
      await act(async () => { await flush(); });
      expect(figureDataURL).toHaveBeenCalledTimes(1);
      for (let i = 0; i < 6; i += 1) {
        await act(async () => {
          vi.advanceTimersByTime(15000);
          await flush();
        });
      }
      expect(figureDataURL).toHaveBeenCalledTimes(5);
      unmount();
    } finally {
      vi.useRealTimers();
    }
  });
});

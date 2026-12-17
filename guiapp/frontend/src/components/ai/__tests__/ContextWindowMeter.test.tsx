import React from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ContextWindowMeter, formatCapacityBucketPercent, formatContextWindowTokens, formatTokensPerSecond } from "../ContextWindowMeter";
import type { ContextWindowBreakdown } from "../useContextWindowUsage";

const capacityBreakdown: ContextWindowBreakdown = {
    systemPrompt: 200,
    messages: 8000,
    toolsBuiltin: 1200,
    toolsMCP: 400,
    toolsSkill: 100,
};

describe("ContextWindowMeter", () => {
    it("shows latest input, usable window, and fill", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" />);
        expect(screen.getByTestId("context-window-meter-value").textContent).toBe("24.0k / 205k");
        expect(screen.getByTestId("context-window-meter-percent").textContent).toBe("12%");
        expect(screen.getByTestId("context-window-meter-fill").style.width).toBe("12%");
    });

    it("marks a pre-request estimate without hiding the current value", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" estimated />);
        expect(screen.getByTestId("context-window-meter-value").textContent).toBe("≈24.0k / 205k");
        expect(screen.getByTestId("context-window-meter-percent").textContent).toBe("12%");
        expect(screen.getByTestId("context-window-meter").getAttribute("title")).toContain("估算");
    });

    it("caps only the bar when provider usage exceeds the usable window", () => {
        render(<ContextWindowMeter lang="en" usedTokens={220000} maxTokens={204800} mutedColor="#667085" />);
        expect(screen.getByTestId("context-window-meter-percent").textContent).toBe("107%");
        expect(screen.getByTestId("context-window-meter-fill").style.width).toBe("100%");
    });

    it("tints the percent badge and fill once usage runs high", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={200000} maxTokens={204800} mutedColor="#667085" />);
        expect(screen.getByTestId("context-window-meter-percent").style.color).toBe("var(--theme-warning, #b7791f)");
        expect(screen.getByTestId("context-window-meter-fill").style.background).toBe("var(--theme-warning, #b7791f)");
    });

    it("never renders a non-zero fill as zero percent", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={192} maxTokens={102400} mutedColor="#667085" />);
        expect(screen.getByTestId("context-window-meter-value").textContent).toBe("192 / 102k");
        expect(screen.getByTestId("context-window-meter-percent").textContent).toBe("<1%");
        expect(screen.getByTestId("context-window-meter-fill").style.width).toBe("1%");
    });

    it("keeps an empty fill at zero percent", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={0} maxTokens={102400} mutedColor="#667085" />);
        expect(screen.getByTestId("context-window-meter-value").textContent).toBe("0 / 102k");
        expect(screen.getByTestId("context-window-meter-percent").textContent).toBe("0%");
        expect(screen.getByTestId("context-window-meter-fill").style.width).toBe("0%");
    });

    it("stays hidden without a resolved model window", () => {
        const { container } = render(<ContextWindowMeter lang="en" usedTokens={100} maxTokens={0} mutedColor="#667085" />);
        expect(container.firstChild).toBeNull();
    });

    it("formats token counts compactly", () => {
        expect(formatContextWindowTokens(999)).toBe("999");
        expect(formatContextWindowTokens(1200)).toBe("1.2k");
        expect(formatContextWindowTokens(1200000)).toBe("1.2M");
    });
});

describe("ContextWindowMeter token speed", () => {
    it("renders the live speed after a divider, past the percent badge", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" tokensPerSecond={42.4} />);
        expect(screen.getByTestId("context-window-meter-tps").textContent).toBe("42 token/秒");
    });

    it("keeps one decimal for slow models", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" tokensPerSecond={3.52} />);
        expect(screen.getByTestId("context-window-meter-tps").textContent).toBe("3.5 token/秒");
    });

    it("renders no speed segment while nothing is streaming", () => {
        render(<ContextWindowMeter lang="en" usedTokens={24000} maxTokens={204800} mutedColor="#667085" />);
        expect(screen.queryByTestId("context-window-meter-tps")).toBeNull();
        render(<ContextWindowMeter lang="en" usedTokens={24000} maxTokens={204800} mutedColor="#667085" tokensPerSecond={0} />);
        expect(screen.queryByTestId("context-window-meter-tps")).toBeNull();
    });

    it("shows the speed segment on the plain meter too", () => {
        // No breakdown / cache rate: the plain branch still carries the speed.
        render(<ContextWindowMeter lang="en" usedTokens={24000} maxTokens={204800} mutedColor="#667085" tokensPerSecond={128} />);
        expect(screen.getByTestId("context-window-meter-tps").textContent).toBe("128 token/s");
    });

    it("dims the chip and stops the dot while the rate is held", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" tokensPerSecond={42.4} tpsLive={false} />);
        const chip = screen.getByTestId("context-window-meter-tps");
        expect(chip.textContent).toBe("42 token/秒");
        expect(chip.style.opacity).toBe("0.62");
        expect(chip.querySelector(".context-meter-live-dot")).toBeNull();
        // The tooltip says what a dimmed figure means.
        expect(chip.getAttribute("title")).toContain("正在执行工具");
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" tokensPerSecond={42.4} />);
        expect(screen.getAllByTestId("context-window-meter-tps")[1].getAttribute("title")).toContain("估算值");
    });

    it("formats the speed like the readout", () => {
        expect(formatTokensPerSecond(42.4)).toBe("42");
        expect(formatTokensPerSecond(128)).toBe("128");
        expect(formatTokensPerSecond(3.52)).toBe("3.5");
        expect(formatTokensPerSecond(0)).toBe("0");
        expect(formatTokensPerSecond(Number.NaN)).toBe("0");
    });
});

describe("ContextWindowMeter capacity card", () => {
    it("stays a plain meter without breakdown or cache data", () => {
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={24000} maxTokens={204800} mutedColor="#667085" />);
        // The plain branch has no hotzone — hover opens nothing.
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter"));
        expect(screen.queryByTestId("context-capacity-card")).toBeNull();
    });

    it("does not open from the row's empty left span", () => {
        render(
            <ContextWindowMeter
                lang="zh-Hans"
                usedTokens={10000}
                maxTokens={100000}
                mutedColor="#667085"
                breakdown={capacityBreakdown}
            />,
        );
        // The hotzone is the visible meter content; a mouseover whose target
        // is the full-width row itself (React derives enter from it) must not
        // fire the hotzone's enter.
        fireEvent.mouseOver(screen.getByTestId("context-window-meter"));
        expect(screen.queryByTestId("context-capacity-card")).toBeNull();
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.getByTestId("context-capacity-card")).not.toBeNull();
    });

    it("opens on hover with sorted buckets, gap row, and cache rate", () => {
        render(
            <ContextWindowMeter
                lang="zh-Hans"
                usedTokens={10000}
                maxTokens={100000}
                mutedColor="#667085"
                breakdown={capacityBreakdown}
                cacheHitRate={0.981}
            />,
        );
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.getByTestId("context-capacity-card").getAttribute("aria-label")).toBe("上下文容量");
        expect(screen.getByTestId("context-capacity-card-header").textContent).toBe("10.0k/100k（10%）");
        // Reference-card order: share descending, dominant class first.
        const card = screen.getByTestId("context-capacity-card");
        const renderedOrder = Array.from(card.querySelectorAll<HTMLElement>('[data-testid^="context-capacity-bucket-"]'))
            .map(el => el.getAttribute("data-testid")?.replace("context-capacity-bucket-", ""));
        expect(renderedOrder).toEqual(["messages", "toolsBuiltin", "toolsMCP", "systemPrompt", "other", "toolsSkill"]);
        expect(screen.getByTestId("context-capacity-bucket-messages").textContent).toContain("80%");
        expect(screen.getByTestId("context-capacity-bucket-other").textContent).toContain("其他");
        expect(screen.getByTestId("context-capacity-cache-rate-value").textContent).toBe("98.1%");
    });

    it("marks a pre-request estimate in the card header too", () => {
        render(
            <ContextWindowMeter
                lang="zh-Hans"
                usedTokens={10000}
                maxTokens={100000}
                mutedColor="#667085"
                estimated
                breakdown={capacityBreakdown}
            />,
        );
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.getByTestId("context-capacity-card-header").textContent).toBe("≈10.0k/100k（10%）");
    });

    it("groups the live speed above the cache rate under one divider", () => {
        const first = render(
            <ContextWindowMeter
                lang="zh-Hans"
                usedTokens={10000}
                maxTokens={100000}
                mutedColor="#667085"
                breakdown={capacityBreakdown}
                cacheHitRate={0.981}
                tokensPerSecond={42.4}
            />,
        );
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.getByTestId("context-capacity-card-tps").textContent).toBe("生成速度42 token/秒");
        expect(screen.getByTestId("context-capacity-cache-rate").textContent).toContain("平均缓存命中率");
        first.unmount();
        // The card without a live speed keeps the cache row alone.
        render(<ContextWindowMeter lang="zh-Hans" usedTokens={10000} maxTokens={100000} mutedColor="#667085" cacheHitRate={0.9} />);
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.getByTestId("context-capacity-card")).not.toBeNull();
        expect(screen.queryByTestId("context-capacity-card-tps")).toBeNull();
    });

    it("hides zero buckets and the cache row when absent", () => {
        render(
            <ContextWindowMeter
                lang="en"
                usedTokens={5000}
                maxTokens={100000}
                mutedColor="#667085"
                breakdown={{ systemPrompt: 0, messages: 5000, toolsBuiltin: 0, toolsMCP: 0, toolsSkill: 0 }}
            />,
        );
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.queryByTestId("context-capacity-bucket-toolsMCP")).toBeNull();
        expect(screen.queryByTestId("context-capacity-bucket-other")).toBeNull();
        expect(screen.queryByTestId("context-capacity-cache-rate")).toBeNull();
    });

    it("closes the card after the mouse-leave grace", async () => {
        // Real timers: the 150ms grace is a real window.setTimeout, and a
        // fake-timer environment would also freeze waitFor's own polling.
        render(
            <ContextWindowMeter
                lang="zh-Hans"
                usedTokens={10000}
                maxTokens={100000}
                mutedColor="#667085"
                breakdown={capacityBreakdown}
            />,
        );
        fireEvent.mouseEnter(screen.getByTestId("context-window-meter-hotzone"));
        expect(screen.getByTestId("context-capacity-card")).not.toBeNull();
        fireEvent.mouseLeave(screen.getByTestId("context-window-meter-hotzone"));
        // Still inside the grace window — the card must survive the flicker.
        expect(screen.getByTestId("context-capacity-card")).not.toBeNull();
        await waitFor(() => expect(screen.queryByTestId("context-capacity-card")).toBeNull(), { timeout: 1500 });
    });

    it("formats bucket shares like the reference card", () => {
        expect(formatCapacityBucketPercent(8000, 10000)).toBe("80");
        expect(formatCapacityBucketPercent(960, 10000)).toBe("9.6");
        expect(formatCapacityBucketPercent(4, 10000)).toBe("<0.1");
        expect(formatCapacityBucketPercent(0, 10000)).toBe("0");
    });
});

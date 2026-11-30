import { describe, expect, it } from "vitest";
import {
  BANNER_WAKE_CAP_MS,
  bannerRetired,
  bannerWakeDelay,
  nextBannerWakeAt,
  nextPeriodStart,
  normalizeBannerCycle,
  normalizeBannerRepeat,
  periodKey,
} from "./pinnedBannerSchedule";

describe("pinnedBannerSchedule", () => {
  it("treats a missing repeat as many and an unknown cycle as forever", () => {
    expect(normalizeBannerRepeat("")).toBe("many");
    expect(normalizeBannerRepeat("ONCE")).toBe("once");
    expect(normalizeBannerCycle("WEEK")).toBe("week");
    expect(normalizeBannerCycle("hourly")).toBe("");
  });

  it("names local days, months, years, and ISO weeks", () => {
    const monday = new Date(2024, 0, 1, 10, 0, 0);
    const nextIsoMonday = new Date(2024, 11, 30, 10, 0, 0);
    const sundayBefore = new Date(2024, 11, 29, 23, 0, 0);
    expect(periodKey("day", monday)).toBe("2024-01-01");
    expect(periodKey("month", monday)).toBe("2024-01");
    expect(periodKey("year", monday)).toBe("2024");
    expect(periodKey("week", monday)).toBe("2024-W01");
    expect(periodKey("week", nextIsoMonday)).toBe("2025-W01");
    expect(periodKey("week", sundayBefore)).toBe("2024-W52");
  });

  it("steps to the next local period, including the Monday after a Monday", () => {
    const monday = new Date(2024, 0, 1, 10, 0, 0);
    const sunday = new Date(2024, 0, 7, 23, 50, 0);
    expect(nextPeriodStart("day", sunday)?.toString()).toBe(new Date(2024, 0, 8).toString());
    expect(nextPeriodStart("week", monday)?.toString()).toBe(new Date(2024, 0, 8).toString());
    expect(nextPeriodStart("week", sunday)?.toString()).toBe(new Date(2024, 0, 8).toString());
    expect(nextPeriodStart("month", new Date(2024, 0, 31, 23))?.toString()).toBe(new Date(2024, 1, 1).toString());
    expect(nextPeriodStart("year", new Date(2024, 11, 31, 23))?.toString()).toBe(new Date(2025, 0, 1).toString());
    expect(nextPeriodStart("", monday)).toBeNull();
  });

  it("hides a once banner for the current period only, and never hides many", () => {
    const now = new Date(2024, 0, 1, 23, 50, 0);
    const clicked = now.toISOString();
    const onceDay = { display_repeat: "once" as const, display_cycle: "day" as const };
    const onceForever = { display_repeat: "once" as const, display_cycle: "" as const };
    const manyDay = { display_repeat: "many" as const, display_cycle: "day" as const };
    expect(bannerRetired(onceDay, clicked, now)).toBe(true);
    expect(bannerRetired(onceDay, clicked, new Date(2024, 0, 2, 0, 1, 0))).toBe(false);
    expect(bannerRetired(onceForever, clicked, new Date(2030, 0, 1))).toBe(true);
    expect(bannerRetired(manyDay, clicked, now)).toBe(false);
    expect(bannerRetired(onceDay, undefined, now)).toBe(false);
    expect(bannerRetired(onceForever, "not-a-date", now)).toBe(false);
  });

  it("wakes a hidden daily banner at the next midnight and caps a weekly wait", () => {
    const now = new Date(2024, 0, 1, 23, 50, 0);
    const clicked = now.toISOString();
    const messages = [
      { id: "daily", display_repeat: "once" as const, display_cycle: "day" as const },
      { id: "weekly", display_repeat: "once" as const, display_cycle: "week" as const },
      { id: "forever", display_repeat: "once" as const, display_cycle: "" as const },
    ];
    const wake = nextBannerWakeAt(messages, { daily: clicked, weekly: clicked, forever: clicked }, now);
    expect(wake?.toString()).toBe(new Date(2024, 0, 2).toString());
    expect(bannerWakeDelay(wake, now)).toBe(10 * 60 * 1000);
    const weekOnly = nextBannerWakeAt(
      [{ id: "weekly", display_repeat: "once", display_cycle: "week" }],
      { weekly: clicked },
      now,
    );
    expect(bannerWakeDelay(weekOnly, now)).toBe(BANNER_WAKE_CAP_MS);
    expect(nextBannerWakeAt(messages, {}, now)).toBeNull();
  });
});

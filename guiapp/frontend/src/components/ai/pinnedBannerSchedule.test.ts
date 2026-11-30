import { describe, expect, it } from "vitest";
import {
  BANNER_WAKE_CAP_MS,
  bannerClickLimit,
  bannerRetired,
  bannerWakeDelay,
  nextBannerWakeAt,
  nextPeriodStart,
  normalizeBannerCycle,
  normalizeBannerRepeat,
  periodKey,
  type BannerAck,
  type BannerCycle,
} from "./pinnedBannerSchedule";

function press(when: Date, cycle: BannerCycle, count = 1): BannerAck {
  return { count, periodKey: periodKey(cycle, when), clickedAt: when.toISOString() };
}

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

  it("hides once after one press, and many after its count, until the next period", () => {
    const now = new Date(2024, 0, 1, 23, 50, 0);
    const onceDay = { display_repeat: "once" as const, display_cycle: "day" as const };
    const onceForever = { display_repeat: "once" as const, display_cycle: "" as const };
    const manyDay = { display_repeat: "many" as const, display_cycle: "day" as const, display_limit: 3 };
    const manyForever = { display_repeat: "many" as const, display_cycle: "" as const, display_limit: 3 };
    const legacyMany = { display_repeat: "many" as const, display_cycle: "day" as const };
    expect(bannerClickLimit(onceDay)).toBe(1);
    expect(bannerClickLimit(legacyMany)).toBe(0);
    expect(bannerRetired(onceDay, press(now, "day"), now)).toBe(true);
    expect(bannerRetired(onceDay, press(now, "day"), new Date(2024, 0, 2, 0, 1, 0))).toBe(false);
    expect(bannerRetired(onceForever, press(now, ""), new Date(2030, 0, 1))).toBe(true);
    expect(bannerRetired(manyDay, press(now, "day", 2), now)).toBe(false);
    expect(bannerRetired(manyDay, press(now, "day", 3), now)).toBe(true);
    expect(bannerRetired(manyDay, press(now, "day", 3), new Date(2024, 0, 2, 0, 1, 0))).toBe(false);
    expect(bannerRetired(manyForever, press(now, "", 3), new Date(2030, 0, 1))).toBe(true);
    expect(bannerRetired(legacyMany, press(now, "day", 9), now)).toBe(false);
    expect(bannerRetired(onceDay, undefined, now)).toBe(false);
    expect(bannerRetired(onceForever, { count: 1, periodKey: "", clickedAt: "not-a-date" }, now)).toBe(true);
    expect(bannerRetired(onceDay, { count: 1, periodKey: "", clickedAt: "not-a-date" }, now)).toBe(false);
  });

  it("wakes a hidden daily banner at the next midnight and caps a weekly wait", () => {
    const now = new Date(2024, 0, 1, 23, 50, 0);
    const messages = [
      { id: "daily", display_repeat: "once" as const, display_cycle: "day" as const },
      { id: "weekly", display_repeat: "once" as const, display_cycle: "week" as const },
      { id: "forever", display_repeat: "once" as const, display_cycle: "" as const },
    ];
    const wake = nextBannerWakeAt(messages, {
      daily: press(now, "day"),
      weekly: press(now, "week"),
      forever: press(now, ""),
    }, now);
    expect(wake?.toString()).toBe(new Date(2024, 0, 2).toString());
    expect(bannerWakeDelay(wake, now)).toBe(10 * 60 * 1000);
    const weekOnly = nextBannerWakeAt(
      [{ id: "weekly", display_repeat: "once", display_cycle: "week" }],
      { weekly: press(now, "week") },
      now,
    );
    expect(bannerWakeDelay(weekOnly, now)).toBe(BANNER_WAKE_CAP_MS);
    expect(nextBannerWakeAt(messages, {}, now)).toBeNull();
  });
});

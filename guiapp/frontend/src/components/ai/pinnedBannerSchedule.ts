// Local calendar rules for a pinned floating banner.
// The Hub stores once/many and an optional period. This computer decides
// whether a recorded button press still hides the card.

export type BannerRepeat = "once" | "many";
export type BannerCycle = "" | "day" | "week" | "month" | "year";

/** A sleeping timer is refreshed at least this often, so a period boundary is not missed by one long wait. */
export const BANNER_WAKE_CAP_MS = 24 * 60 * 60 * 1000;

const MIN_WAKE_MS = 1000;

export function normalizeBannerRepeat(raw: unknown): BannerRepeat {
  return String(raw ?? "").trim().toLowerCase() === "once" ? "once" : "many";
}

export function normalizeBannerCycle(raw: unknown): BannerCycle {
  switch (String(raw ?? "").trim().toLowerCase()) {
    case "day":
    case "week":
    case "month":
    case "year":
      return String(raw).trim().toLowerCase() as BannerCycle;
    default:
      return "";
  }
}

function pad2(value: number): string {
  return value < 10 ? `0${value}` : String(value);
}

/**
 * periodKey names the local calendar period that contains when.
 * Week keys are ISO weeks (Monday, week-year). The day count uses UTC
 * arithmetic on the local year-month-day so a daylight-saving hour cannot
 * move the week.
 */
export function periodKey(cycle: BannerCycle, when: Date): string {
  if (!cycle) return "";
  const year = when.getFullYear();
  const month = when.getMonth() + 1;
  const day = when.getDate();
  if (cycle === "day") return `${year}-${pad2(month)}-${pad2(day)}`;
  if (cycle === "month") return `${year}-${pad2(month)}`;
  if (cycle === "year") return String(year);
  const utc = new Date(Date.UTC(year, when.getMonth(), day));
  const weekDay = utc.getUTCDay() || 7;
  utc.setUTCDate(utc.getUTCDate() + 4 - weekDay);
  const isoYear = utc.getUTCFullYear();
  const yearStart = Date.UTC(isoYear, 0, 1);
  const week = Math.ceil(((utc.getTime() - yearStart) / 86400000 + 1) / 7);
  return `${isoYear}-W${pad2(week)}`;
}

/** nextPeriodStart is the first local instant of the following period, always after now. */
export function nextPeriodStart(cycle: BannerCycle, now: Date): Date | null {
  if (!cycle) return null;
  const year = now.getFullYear();
  const month = now.getMonth();
  const day = now.getDate();
  if (cycle === "day") return new Date(year, month, day + 1);
  if (cycle === "month") return new Date(year, month + 1, 1);
  if (cycle === "year") return new Date(year + 1, 0, 1);
  const weekDay = now.getDay() || 7;
  return new Date(year, month, day + (8 - weekDay));
}

/** One computer's presses of one banner. An empty periodKey is a legacy row. */
export interface BannerAck {
  count: number;
  periodKey: string;
  clickedAt: string;
}

/**
 * How many presses retire the banner. Once is always 1. Many uses the
 * admin's count. Zero stays up: 永久显示, or a pin stored before the count.
 */
export function bannerClickLimit(message: {
  display_repeat: BannerRepeat;
  display_limit?: number;
}): number {
  if (message.display_repeat === "once") return 1;
  const n = Math.floor(Number(message.display_limit) || 0);
  if (!Number.isFinite(n) || n < 1) return 0;
  return Math.min(n, 999);
}

function ackStillInPeriod(message: { display_cycle: BannerCycle }, ack: BannerAck, now: Date): boolean {
  if (!message.display_cycle) return true;
  const nowKey = periodKey(message.display_cycle, now);
  if (ack.periodKey) return ack.periodKey === nowKey;
  const clicked = new Date(ack.clickedAt);
  if (Number.isNaN(clicked.getTime())) return false;
  return periodKey(message.display_cycle, clicked) === nowKey;
}

export function bannerRetired(
  message: { display_repeat: BannerRepeat; display_cycle: BannerCycle; display_limit?: number },
  ack: BannerAck | undefined,
  now: Date,
): boolean {
  const limit = bannerClickLimit(message);
  if (!ack || limit <= 0 || ack.count < 1) return false;
  if (!ackStillInPeriod(message, ack, now)) return false;
  return ack.count >= limit;
}

export function nextBannerWakeAt(
  messages: Array<{ id: string; display_repeat: BannerRepeat; display_cycle: BannerCycle; display_limit?: number }>,
  acks: Record<string, BannerAck | undefined>,
  now: Date,
): Date | null {
  let soonest: Date | null = null;
  for (const message of messages) {
    if (!bannerRetired(message, acks[message.id], now)) continue;
    const next = nextPeriodStart(message.display_cycle, now);
    if (!next) continue;
    if (!soonest || next.getTime() < soonest.getTime()) soonest = next;
  }
  return soonest;
}

export function bannerWakeDelay(wake: Date | null, now: Date, capMs = BANNER_WAKE_CAP_MS): number | null {
  if (!wake) return null;
  return Math.min(Math.max(wake.getTime() - now.getTime(), MIN_WAKE_MS), capMs);
}

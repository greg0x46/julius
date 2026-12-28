import type { CategorySpendingItem } from "../api/contracts";
import { periodNavigation } from "../components/filters/periodNavigation";
import { compareDecimals, isZeroDecimal, multiplyDecimals, portfolioRatio, roundDecimal, subtractDecimals } from "./decimal";

export interface DateWindow {
  from: string;
  to: string;
}

const DAY = 86_400_000;
const time = (day: string) => Date.parse(`${day}T00:00:00Z`);
const dayOf = (instant: number) => new Date(instant).toISOString().slice(0, 10);

/**
 * The two windows to compare. A period still in progress is cut at today and
 * compared with the same stretch of the previous one: ten days against a full
 * month would always read as a drop. Null when there is nothing to compare
 * (the whole period, or one that has not started).
 */
export function comparisonWindows(
  period: { from: string | null; to: string | null },
  today: string,
): { current: DateWindow; previous: DateWindow } | null {
  const { from, to } = period;
  if (from === null || to === null || from > today) return null;
  const previous = periodNavigation(from, to)?.previous;
  if (!previous) return null;
  const [previousFrom, previousTo] = previous;
  if (to <= today) return { current: { from, to }, previous: { from: previousFrom, to: previousTo } };

  // Same calendar position: whole months elapsed, then the day of the month.
  const start = new Date(time(from));
  const now = new Date(time(today));
  let cut: string;
  if (start.getUTCDate() === 1 && previousFrom.endsWith("-01")) {
    const months = (now.getUTCFullYear() - start.getUTCFullYear()) * 12 + now.getUTCMonth() - start.getUTCMonth();
    const month = new Date(time(previousFrom));
    month.setUTCMonth(month.getUTCMonth() + months);
    const lastDay = new Date(month);
    lastDay.setUTCMonth(lastDay.getUTCMonth() + 1, 0);
    month.setUTCDate(Math.min(now.getUTCDate(), lastDay.getUTCDate()));
    cut = dayOf(month.getTime());
  } else {
    cut = dayOf(time(previousFrom) + Math.round((now.getTime() - start.getTime()) / DAY) * DAY);
  }
  return {
    current: { from, to: today },
    previous: { from: previousFrom, to: cut < previousTo ? cut : previousTo },
  };
}

/**
 * Whether records starting on `since` cover the window. A quiet first few days
 * (up to three, and a tenth of the window) are not missing history.
 */
export function coversWindow(since: string, { from, to }: DateWindow): boolean {
  const days = (time(to) - time(from)) / DAY + 1;
  return (time(since) - time(from)) / DAY <= Math.min(3, Math.floor(days / 10));
}

export type ChangeKind = "up" | "down" | "stable" | "new";

export interface AmountChange {
  before: string;
  now: string;
  /** Unsigned size of the move; `kind` carries the direction. */
  amount: string;
  kind: ChangeKind;
}

export interface CategoryComparison {
  total: AmountChange;
  /** By category id (null: uncategorized). */
  categories: Map<string | null, AmountChange>;
}

/** Moves under this share of the previous amount are noise, not a change. */
const stableShare = "0.05";

export function amountChange(before: string, now: string, tolerance = stableShare): AmountChange {
  const change = subtractDecimals(now, before);
  const down = change.startsWith("-");
  const amount = down ? change.slice(1) : change;
  const stable =
    isZeroDecimal(roundDecimal(amount, 2)) || compareDecimals(amount, multiplyDecimals(before, tolerance)) < 0;
  return { before, now, amount, kind: stable ? "stable" : isZeroDecimal(before) ? "new" : down ? "down" : "up" };
}

/** The move as a signed whole percentage of the previous amount; null when it has no direction. */
export function changePercent({ before, amount, kind }: AmountChange): number | null {
  if (kind !== "up" && kind !== "down") return null;
  const ratio = portfolioRatio(amount, before);
  if (ratio === null) return null;
  const percent = Number(roundDecimal(multiplyDecimals(ratio, "100"), 0));
  return kind === "down" ? -percent : percent;
}

/** Every category of either window; one absent from a window counts as zero there. */
export function compareCategories(
  current: { total: string; items: CategorySpendingItem[] },
  previous: { total: string; items: CategorySpendingItem[] },
): CategoryComparison {
  const now = new Map(current.items.map((item) => [item.category_id, item.amount]));
  const before = new Map(previous.items.map((item) => [item.category_id, item.amount]));
  const ids = new Set([...now.keys(), ...before.keys()]);
  return {
    // The total is one figure, so even a small move is worth its amount.
    total: amountChange(previous.total, current.total, "0"),
    categories: new Map([...ids].map((id) => [id, amountChange(before.get(id) ?? "0.00", now.get(id) ?? "0.00")])),
  };
}

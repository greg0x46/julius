import type { CategoryBreakdown, CategoryDirection } from "../api/contracts";
import {
  compareCategories,
  comparisonWindows,
  coversWindow,
  type CategoryComparison,
  type DateWindow,
} from "../presentation/categoryChanges";
import { useCategoryBreakdown } from "./useCategoryBreakdown";
import type { Period } from "./usePeriod";
import { useTimelineDataRange } from "./useTimelineDataRange";
import { useToday } from "./useToday";

type Windows = { current: DateWindow; previous: DateWindow };

export type CategoryComparisonState =
  /** The period has no previous one to compare with. */
  | { status: "none" }
  | { status: "loading"; windows: Windows }
  | { status: "error"; windows: Windows; retry: () => void }
  /** The records start after the previous window does, so its amounts are unknown, not zero. */
  | { status: "no-history"; windows: Windows; since: string }
  /** A window has no total for lack of a rate. */
  | { status: "unvalued"; windows: Windows; missing: { window: DateWindow; data: CategoryBreakdown }[] }
  | { status: "ready"; windows: Windows; comparison: CategoryComparison; previous: CategoryBreakdown };

/** The period's categories against the previous one's; `currencyCode` is the currency it is shown in. */
export function useCategoryComparison(
  period: Period,
  direction: CategoryDirection,
  currencyCode: string | undefined,
): CategoryComparisonState {
  const windows = comparisonWindows(period, useToday().format("YYYY-MM-DD"));
  const current = useCategoryBreakdown(windows?.current ?? period, direction, windows !== null);
  const previous = useCategoryBreakdown(windows?.previous ?? period, direction, windows !== null);
  const history = useTimelineDataRange(windows !== null);
  if (!windows) return { status: "none" };

  // Separate reads: one may be refreshed in another reference currency before the others.
  const mismatched = [current.data, previous.data].some(
    (data) => data && currencyCode !== undefined && data.currency_code !== currencyCode,
  );
  if (history.isLoading || current.isLoading || previous.isLoading || (mismatched && (current.isFetching || previous.isFetching))) {
    return { status: "loading", windows };
  }
  // A failed refetch keeps the old data: never subtract across refreshes.
  if (history.error || !history.range || current.error || previous.error || !current.data || !previous.data || mismatched) {
    return {
      status: "error",
      windows,
      retry: () => {
        if (history.error || !history.range) void history.refetch();
        if (current.error || !current.data || mismatched) void current.refetch();
        if (previous.error || !previous.data || mismatched) void previous.refetch();
      },
    };
  }
  if (!coversWindow(history.range.from, windows.previous)) {
    return { status: "no-history", windows, since: history.range.from };
  }
  const { total: now, items } = current.data;
  const { total: before, items: previousItems } = previous.data;
  if (now === null || before === null) {
    const missing = [
      { window: windows.current, data: current.data },
      { window: windows.previous, data: previous.data },
    ].filter(({ data }) => data.total === null);
    return { status: "unvalued", windows, missing };
  }
  return {
    status: "ready",
    windows,
    comparison: compareCategories({ total: now, items }, { total: before, items: previousItems }),
    previous: previous.data,
  };
}

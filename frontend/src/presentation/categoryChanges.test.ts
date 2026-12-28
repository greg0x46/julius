import { describe, expect, it } from "vitest";
import type { CategorySpendingItem } from "../api/contracts";
import { amountChange, changePercent, compareCategories, comparisonWindows, coversWindow } from "./categoryChanges";

const item = (id: string | null, amount: string): CategorySpendingItem => ({
  category_id: id, category_name: id ?? "Sem categoria", category_icon: "", category_color: "", amount, source: "real",
});

describe("comparisonWindows", () => {
  it.each([
    ["a finished month", "2026-03-01", "2026-03-31", "2026-05-10", "2026-03-31", "2026-02-01", "2026-02-28"],
    ["a month in progress", "2026-05-01", "2026-05-31", "2026-05-10", "2026-05-10", "2026-04-01", "2026-04-10"],
    ["a day the previous month lacks", "2026-03-01", "2026-03-31", "2026-03-30", "2026-03-30", "2026-02-01", "2026-02-28"],
    ["a year in progress", "2026-01-01", "2026-12-31", "2026-03-15", "2026-03-15", "2025-01-01", "2025-03-15"],
    ["loose days in progress", "2026-05-05", "2026-05-14", "2026-05-07", "2026-05-07", "2026-04-25", "2026-04-27"],
    ["days ending today", "2026-05-05", "2026-05-14", "2026-05-14", "2026-05-14", "2026-04-25", "2026-05-04"],
  ])("compares %s", (_name, from, to, today, currentTo, previousFrom, previousTo) => {
    expect(comparisonWindows({ from, to }, today)).toEqual({
      current: { from, to: currentTo },
      previous: { from: previousFrom, to: previousTo },
    });
  });

  it("has nothing to compare for the whole period or a future one", () => {
    expect(comparisonWindows({ from: null, to: null }, "2026-05-10")).toBeNull();
    expect(comparisonWindows({ from: "2026-06-01", to: "2026-06-30" }, "2026-05-10")).toBeNull();
  });
});

it("classifies each category, counting an absent one as zero", () => {
  const { total, categories } = compareCategories(
    { total: "329.10", items: [item("up", "120.00"), item("noise", "104.99"), item("edge", "105.00"), item(null, "5.00")] },
    { total: "380.00", items: [item("up", "100.00"), item("noise", "100.00"), item("edge", "100.00"), item("gone", "80.00")] },
  );
  expect(total).toMatchObject({ kind: "down", amount: "50.90" });
  expect([...categories].map(([id, { kind, amount }]) => [id, kind, amount])).toEqual([
    ["up", "up", "20.00"],
    ["noise", "stable", "4.99"],
    ["edge", "up", "5.00"],
    [null, "new", "5.00"],
    ["gone", "down", "80.00"],
  ]);
});

it("reports even a small move of the total", () => {
  expect(compareCategories({ total: "99.00", items: [] }, { total: "100.00", items: [] }).total).toMatchObject({ kind: "down", amount: "1.00" });
});

it.each([
  ["1541.38", "1090.47", -29],
  ["100.00", "110.00", 10],
  ["80.00", "0.00", -100],
  ["5.00", "105.00", 2000],
  ["100.00", "101.00", null],
  ["0.00", "50.00", null],
])("reads %s to %s as %s percent", (before, now, percent) => {
  expect(changePercent(amountChange(before, now))).toBe(percent);
});

it.each([
  ["2024-06-01", "2025-01-01", "2025-12-31", true],
  ["2025-01-02", "2025-01-01", "2025-12-31", true],
  ["2025-01-05", "2025-01-01", "2025-12-31", false],
  ["2025-02-03", "2025-02-01", "2025-02-28", true],
  ["2025-02-02", "2025-02-01", "2025-02-05", false],
])("history from %s covers %s to %s: %s", (since, from, to, covered) => {
  expect(coversWindow(since, { from, to })).toBe(covered);
});

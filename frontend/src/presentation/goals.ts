import { translate, type Language } from "../i18n/messages";
import type { Goal, GoalMetric, GoalProjection } from "../api/contracts";
import { compareDecimals, isZeroDecimal, multiplyDecimals } from "./decimal";

export const goalMetricLabel: Record<GoalMetric, string> = {
  invested_value: "Valor investido (valor de mercado)",
};

/** The exact ratio ("0.4521") as a whole percent; it passes 100 once the goal is reached. */
export function goalPercent(progress: string): number {
  const percent = Math.max(0, Math.round(Number(multiplyDecimals(progress, "100"))));
  return compareDecimals(progress, "1") < 0 ? Math.min(99, percent) : percent;
}

export function goalMonthsLabel(months: number, language: Language = "pt-BR"): string {
  return months === 1 ? translate(language, "oneMonth") : translate(language, "manyMonths").replace("{count}", String(months));
}

/** Whether the goal is there today; a projected goal leaves out operations dated ahead, which progress includes. */
export function goalReached(goal: Goal): boolean {
  return goal.projection !== null ? goal.projection.status === "reached" : compareDecimals(goal.progress, "1") >= 0;
}

/** What to deposit a month: this month's remainder when it is the last deposit needed. */
export function neededContribution(projection: GoalProjection): string {
  return isZeroDecimal(projection.required_monthly_contribution)
    ? projection.missing_this_month
    : projection.required_monthly_contribution;
}

/** The goal Home shows: the active one or, while none is, the first of the Metas page order. */
export function primaryGoal(goals: Goal[]): Goal | undefined {
  return goals.find((goal) => goal.is_active) ?? sortGoals(goals)[0];
}

/** Open goals first, then reached ones; each group from the smallest target to the largest. */
export function sortGoals(goals: Goal[]): Goal[] {
  return [...goals].sort(
    (a, b) =>
      Number(goalReached(a)) - Number(goalReached(b)) ||
      compareDecimals(a.target_amount, b.target_amount) ||
      a.name.localeCompare(b.name, "pt-BR"),
  );
}

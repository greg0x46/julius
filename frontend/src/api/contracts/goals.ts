import {
  dateOnlyPattern,
  decimal,
  isNullableString,
  isUuid,
  isValidDate,
  nullableDecimal,
  requiredRecord,
} from "./shared";

export const goalMetrics = ["invested_value"] as const;

/** The contribution_day that means the last day of every month. */
export const lastDayOfMonth = 31;

export type GoalMetric = (typeof goalMetrics)[number];

export const goalProjectionStatuses = ["reached", "on_track", "behind"] as const;

export type GoalProjectionStatus = (typeof goalProjectionStatuses)[number];

/**
 * The goal at its target date. Computed by the backend from the investments'
 * average monthly return and contribution; projected_value assumes no new
 * contributions. Null when the goal has
 * no future date.
 */
export interface GoalProjection {
  status: GoalProjectionStatus;
  months_remaining: number;
  /** Compounded average monthly return (ratio, negative for a loss); null when there is too little history, and the projection then assumes no appreciation. */
  monthly_return: string | null;
  /** First day of the history the return was measured over. */
  return_from: string | null;
  /** Some position could not be measured and was left out of the return. */
  return_partial: boolean;
  projected_value: string;
  projected_progress: string;
  /** What is left of this month's contribution, fixed when the month begins; "0" once made. */
  missing_this_month: string;
  /** End-of-month deposit each following month takes to reach the target on the date; "0" when none is needed. */
  required_monthly_contribution: string;
  /** Contributions minus withdrawals per month over up to 12 months (zero for a net withdrawal); null when there is too little history. The status compares it with the required one. */
  average_monthly_contribution: string | null;
  /** Some position's movements are unknown, so the average may be off. */
  average_contribution_partial: boolean;
}

export interface Goal {
  id: string;
  name: string;
  metric: GoalMetric;
  target_amount: string;
  target_date: string | null;
  notes: string | null;
  /** At most one goal is active: Home shows it and its contribution enters the projected balance. */
  is_active: boolean;
  /** Day of the month (1-31) the contribution is projected on; 31 is the last day of any month. */
  contribution_day: number;
  current_value: string;
  /** Ratio of current_value to target_amount; above "1" once the goal is reached. */
  progress: string;
  projection: GoalProjection | null;
  currency_code: string;
  created_at: string;
  updated_at: string;
}

export interface GoalWrite {
  name: string;
  metric: GoalMetric;
  target_amount: string;
  target_date: string | null;
  notes: string | null;
  contribution_day: number;
}

const goalKeys = [
  "id",
  "name",
  "metric",
  "target_amount",
  "target_date",
  "notes",
  "is_active",
  "contribution_day",
  "current_value",
  "progress",
  "projection",
  "currency_code",
  "created_at",
  "updated_at",
] as const;

const projectionKeys = [
  "status",
  "months_remaining",
  "monthly_return",
  "return_from",
  "return_partial",
  "projected_value",
  "projected_progress",
  "missing_this_month",
  "required_monthly_contribution",
  "average_monthly_contribution",
  "average_contribution_partial",
] as const;

function parseProjection(value: unknown): GoalProjection | null {
  if (value === null) return null;
  const item = requiredRecord(value, projectionKeys, "Projeção inválida.");
  if (
    !goalProjectionStatuses.includes(item.status as GoalProjectionStatus) ||
    !Number.isInteger(item.months_remaining) ||
    (item.months_remaining as number) < 1 ||
    !(item.return_from === null || (typeof item.return_from === "string" && dateOnlyPattern.test(item.return_from))) ||
    typeof item.return_partial !== "boolean" ||
    typeof item.average_contribution_partial !== "boolean"
  ) {
    throw new TypeError("Projeção inválida.");
  }
  return {
    status: item.status as GoalProjectionStatus,
    months_remaining: item.months_remaining as number,
    monthly_return: nullableDecimal(item.monthly_return),
    return_from: item.return_from as string | null,
    return_partial: item.return_partial,
    projected_value: decimal(item.projected_value),
    projected_progress: decimal(item.projected_progress),
    missing_this_month: decimal(item.missing_this_month),
    required_monthly_contribution: decimal(item.required_monthly_contribution),
    average_monthly_contribution: nullableDecimal(item.average_monthly_contribution),
    average_contribution_partial: item.average_contribution_partial,
  };
}

export function parseGoal(value: unknown): Goal {
  const item = requiredRecord(value, goalKeys, "Meta inválida.");
  if (
    typeof item.id !== "string" ||
    !isUuid(item.id) ||
    typeof item.name !== "string" ||
    item.name.trim() === "" ||
    !goalMetrics.includes(item.metric as GoalMetric) ||
    !(item.target_date === null || (typeof item.target_date === "string" && dateOnlyPattern.test(item.target_date))) ||
    !isNullableString(item.notes) ||
    typeof item.is_active !== "boolean" ||
    !Number.isInteger(item.contribution_day) ||
    (item.contribution_day as number) < 1 ||
    (item.contribution_day as number) > lastDayOfMonth ||
    typeof item.currency_code !== "string" ||
    item.currency_code.length !== 3 ||
    !isValidDate(item.created_at) ||
    !isValidDate(item.updated_at)
  ) {
    throw new TypeError("Meta inválida.");
  }
  return {
    id: item.id,
    name: item.name,
    metric: item.metric as GoalMetric,
    target_amount: decimal(item.target_amount),
    target_date: item.target_date as string | null,
    notes: item.notes as string | null,
    is_active: item.is_active,
    contribution_day: item.contribution_day as number,
    current_value: decimal(item.current_value),
    progress: decimal(item.progress),
    projection: parseProjection(item.projection),
    currency_code: item.currency_code,
    created_at: item.created_at,
    updated_at: item.updated_at,
  };
}

export function parseGoalList(value: unknown): Goal[] {
  const payload = requiredRecord(value, ["items"], "Lista de metas inválida.");
  if (!Array.isArray(payload.items)) throw new TypeError("Lista de metas inválida.");
  return payload.items.map(parseGoal);
}

import { useTranslation } from "../../i18n/context";
import { useId } from "react";

import { lastDayOfMonth, type Goal } from "../../api/contracts";
import { formatDateOnly } from "../../presentation/dates";
import { zonedToday } from "../../presentation/timezone";
import { useTimezone } from "../../hooks/useTimezone";
import { goalMonthsLabel, goalPercent, goalReached } from "../../presentation/goals";
import { InvestmentHint } from "../investments/InvestmentHint";
import { InfoCircleOutlined } from "../ui/icons";
import { GoalIcon, TargetDateIcon } from "./GoalIcons";
import { GoalProgressRing, type GoalProgressTone } from "./GoalProgressRing";
import { GoalProjection } from "./GoalProjection";
import { Money } from "../shared/Money";
import { RecordMenu } from "../shared/RecordMenu";
import { StatusTag } from "../shared/StatusTag";
import { useConfirm } from "../shared/useConfirm";

/**
 * One goal as a card: where it stands against its target. Editar and
 * Excluir live in one "···" menu on the title line. A behind/reached goal
 * gets a quiet colour cue (icon, ring, top edge, status tag) — on track
 * carries no top edge or tag, per the app's "no tag for the common case" rule.
 */
export function GoalCard({
  goal,
  busy,
  onEdit,
  onSetActive,
  onRemove,
}: {
  goal: Goal;
  busy: boolean;
  onEdit: (goal: Goal) => void;
  onSetActive: (goal: Goal, active: boolean) => void;
  onRemove: (goal: Goal) => void;
}) {
  const { t, language } = useTranslation();
  const confirm = useConfirm();
  const headingId = useId();
  const today = zonedToday(useTimezone());
  const percent = goalPercent(goal.progress);
  const reached = goalReached(goal);
  const behind = !reached && goal.projection?.status === "behind";
  const tone: GoalProgressTone = reached ? "success" : behind ? "warning" : "accent";

  const dueToday = goal.target_date === today;
  const plan =
    goal.projection === null
      ? t(dueToday ? "activeGoalDueToday" : "activeGoalWithoutDate")
      : goal.contribution_day === lastDayOfMonth
        ? t("activeGoalLastDay")
        : t("activeGoalDay", { day: String(goal.contribution_day) });
  const planHint = t(goal.projection !== null ? "activeGoalHint" : dueToday ? "activeGoalDueTodayHint" : "activeGoalWithoutDateHint");

  return (
    <section
      className={["section", "goal-card", `goal-card-${reached ? "reached" : behind ? "behind" : "ontrack"}`].join(" ")}
      aria-labelledby={headingId}
    >
      <div className="section-body">
        <header className="goal-card-header">
          <span className="goal-card-icon" aria-hidden="true">
            <GoalIcon reached={reached} />
          </span>
          <div className="goal-card-heading">
            <h2 id={headingId}>{goal.name}</h2>
            <p className="goal-metric">{t("investedValue")}</p>
          </div>
          <RecordMenu
            label={t("actionsFor", { name: goal.name })}
            items={[
              {
                key: "active",
                label: goal.is_active ? t("deactivateGoal") : t("activateGoal"),
                disabled: busy,
                onClick: () => onSetActive(goal, !goal.is_active),
              },
              { key: "edit", label: t("editGoal"), onClick: () => onEdit(goal) },
              {
                key: "delete",
                label: t("deleteGoal"),
                danger: true,
                disabled: busy,
                onClick: () =>
                  confirm({
                    title: t("deleteGoal"),
                    description: t("deleteGoalHint"),
                    onConfirm: () => onRemove(goal),
                  }),
              },
            ]}
          />
        </header>
        <div className="goal-summary">
          <GoalProgressRing percent={percent} tone={tone} label={t("goalProgress", { name: goal.name })} />
          <div className="goal-figures-col">
            <div className="goal-figures">
              <Money currencyCode={goal.currency_code} value={goal.current_value} tone="balance" size="hero" />
              <span className="goal-target">
                {t("of")} <Money currencyCode={goal.currency_code} value={goal.target_amount} tone="neutral" />
              </span>
            </div>
            {goal.is_active && <StatusTag tone="info">{t("activeGoal")}</StatusTag>}
            {reached ? (
              <StatusTag tone="success">{t("goalReached")}</StatusTag>
            ) : behind ? (
              <StatusTag tone="warning">{t("behindPace")}</StatusTag>
            ) : null}
          </div>
        </div>
        <p className="goal-date">
          <TargetDateIcon />
          <span>
            {goal.target_date === null
              ? t("noTargetDate")
              : `${formatDateOnly(goal.target_date, language)}${goal.projection !== null ? t("monthRemaining").replace("{months}", goalMonthsLabel(goal.projection.months_remaining, language)) : ""}`}
          </span>
        </p>
        <GoalProjection goal={goal} />
        {goal.is_active && !reached && (
          <p className="goal-note">
            {plan}
            <InvestmentHint label={`${plan}: ${planHint}`} content={planHint}>
              <InfoCircleOutlined className="goal-projection-info" />
            </InvestmentHint>
          </p>
        )}
        {goal.notes !== null && <p className="goal-note">{goal.notes}</p>}
      </div>
    </section>
  );
}

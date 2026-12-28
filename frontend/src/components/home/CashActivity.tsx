import type { TransactionFilters } from "../../api/contracts";
import type { ReactNode } from "react";
import { useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "../../i18n/context";
import { useMonthTimeline } from "../../hooks/useMonthTimeline";
import { useTransactions, currentMonthFilters } from "../../hooks/useTransactions";
import { useTimezone } from "../../hooks/useTimezone";
import { useToday } from "../../hooks/useToday";
import { formatCompactDay, formatDayMonth } from "../../presentation/dates";
import { upcomingPayments } from "../../presentation/chartEvents";
import { simulateExpense } from "../../presentation/dailyAllowance";
import { reportingError } from "../../presentation/reporting";
import { filtersToSearchParams } from "../filters/filterUrl";
import { Section } from "../layout";
import { Money } from "../shared/Money";
import { UnavailableState } from "../AsyncState";
import { Popover, Skeleton } from "../ui";

export function ExpensePreview() {
  const { t, hidden } = useTranslation();
  const { base, currencyCode, error } = useMonthTimeline();
  const [input, setInput] = useState("");
  if (!base?.points.length || reportingError(error) || hidden) return null;
  const amount = input.trim().replace(",", ".");
  const preview = /^\d{1,16}(\.\d{1,2})?$/.test(amount) ? simulateExpense(base, amount) : null;
  return (
    <Popover
      trigger="click"
      placement="bottomRight"
      onOpenChange={(open) => {
        if (!open) setInput("");
      }}
      content={
        <div className="expense-preview">
          <label>
            {t("simulateHint")} ({currencyCode})
            <input inputMode="decimal" value={input} onChange={(event) => setInput(event.target.value)} />
          </label>
          <output>
            {preview ? (
              <>
                <span>
                  {t("worstDay")} <Money value={preview.low} tone="balance" />
                </span>
                <span>
                  {t("dailyAllowance")} <Money value={preview.allowance} tone="neutral" />
                </span>
                <span>
                  {t("projected")} <Money value={preview.end} tone="balance" />
                </span>
              </>
            ) : (
              "—"
            )}
          </output>
        </div>
      }
    >
      <button type="button" className="simulate-trigger">
        {t("simulateNow")}
      </button>
    </Popover>
  );
}

export function Upcoming() {
  const { t, language } = useTranslation();
  const timeline = useMonthTimeline();
  const entries = timeline.base && upcomingPayments(timeline.base.entries, t("eventBill"));
  return (
    <Section title={t("upcomingView")}>
      {timeline.base?.goal_contribution_unavailable && <p className="home-tile-note">{t("goalContributionUnavailable")}</p>}
      {timeline.isLoading ? (
        <Skeleton active />
      ) : !entries || reportingError(timeline.error) ? (
        <UnavailableState onRetry={() => void timeline.refetch()}>{t("balanceLoadError")}</UnavailableState>
      ) : !entries.length ? (
        t("noUpcoming")
      ) : (
        <div className="activity-scroll">
          {entries.map((entry, index) => (
            <div key={index} className="figure-row">
              <span>
                {entry.description}
                <small>{formatDayMonth(entry.date, language)}</small>
              </span>
              <Money
                value={entry.amount}
                currencyCode={timeline.currencyCode}
                report
                tone="flow"
                direction="outflow"
              />
            </div>
          ))}
        </div>
      )}
    </Section>
  );
}

export function Recent() {
  const { t } = useTranslation();
  const timezone = useTimezone();
  const today = useToday();
  const filters = {
    ...currentMonthFilters(timezone),
    date_from: today.add(-29, "day").format("YYYY-MM-DD"),
    date_to: today.format("YYYY-MM-DD"),
  };
  return <ActivityList title={t("recentView")} filters={filters} limit={4} />;
}

export function ActivityList({
  title,
  filters,
  limit,
  children,
}: {
  title: string;
  filters: TransactionFilters;
  limit: number;
  children?: ReactNode;
}) {
  const { t, language } = useTranslation();
  const timezone = useTimezone();
  const query = useTransactions(filters, "none", 1, limit);
  const scope = filters.date_from ? filters : { ...filters, period: "all" };
  return (
    <Section
      title={title}
      trailing={<Link to={`/transacoes?${filtersToSearchParams(scope)}`}>{t("viewTransactions")}</Link>}
    >
      {children}
      {query.isPending ? (
        <Skeleton active />
      ) : !query.data ? (
        <UnavailableState onRetry={() => void query.refetch()}>{t("retry")}</UnavailableState>
      ) : !query.data.items.length ? (
        t("noRecent")
      ) : (
        query.data.items.map((item) => {
          const money = item.effective_money;
          const params = filtersToSearchParams({
            ...scope,
            description: item.description,
            account_ids: [item.account.id],
          });
          return (
            <Link className="figure-row" key={item.id} to={`/transacoes?${params}`}>
              <span>
                {item.description ?? item.account.name}
                <small>
                  {item.occurred_at && formatCompactDay(item.occurred_at, timezone, language)} ·{" "}
                  {item.internal_category?.name ?? t("uncategorized")}
                </small>
              </span>
              {money ? (
                <Money
                  value={money.value}
                  currencyCode={money.currency_code}
                  tone="flow"
                  direction={item.classification}
                />
              ) : (
                "—"
              )}
            </Link>
          );
        })
      )}
    </Section>
  );
}

import { CategoryChange, ComparisonNote, UnknownChange } from "./CategoryChange";
import { useCategoryComparison, type CategoryComparisonState } from "../../hooks/useCategoryComparison";
import { useTranslation } from "../../i18n/context";
import { translate, type Language } from "../../i18n/messages";
import { Skeleton } from "../ui";
import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";

import { ReportValuation } from "../shared/ReportValuation";
import { ReportingDetails } from "../shared/ReportingDetails";
import { reportingLabel } from "../../presentation/reporting";
import type { CategoryBreakdown, CategoryDirection, CategorySpendingItem } from "../../api/contracts";
import { useCategoryBreakdown } from "../../hooks/useCategoryBreakdown";
import type { Period } from "../../hooks/usePeriod";
import { categoryPalette, otherCategoriesColor, uncategorizedColor } from "../../presentation/chartColors";
import { compareDecimals, isZeroDecimal, portfolioRatio } from "../../presentation/decimal";
import { formatReportMoney } from "../../presentation/money";
import { UnavailableState } from "../AsyncState";
import { filtersToSearchParams } from "../filters/filterUrl";
import { PageTabs, Section } from "../layout";

function percent(ratio: number, language: Language) {
  const value = ratio * 100;
  return value > 0 && value < 0.1
    ? language === "en"
      ? "<0.1%"
      : "<0,1%"
    : `${new Intl.NumberFormat(language, { minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(value)}%`;
}

function transactionLink(period: Period, classification: CategoryDirection, item?: CategorySpendingItem) {
  const params = filtersToSearchParams({
    ...(period.from === null ? { period: "all" } : { date_from: period.from, date_to: period.to }),
    classification,
    category_ids: item?.category_id ? [item.category_id] : [],
    uncategorized: item ? item.category_id === null : null,
  });
  return `/transacoes?${params}`;
}

interface Slice {
  key: string;
  name: string;
  amount: string;
  value: number;
  color: string;
  item: CategorySpendingItem;
}

/**
 * Every category, biggest first. Colours follow that order (see
 * `categoryPalette`, which keeps the income/expense green and red out of it);
 * past the palette they share one neutral instead of repeating a hue, and the
 * list names each one. "Sem categoria" is its own neutral: it is the absence
 * of a category, not one more.
 */
function toSlices(items: CategorySpendingItem[], language: Language, total: string): Slice[] {
  let nextColor = 0;
  return [...items]
    .sort((a, b) => compareDecimals(b.amount, a.amount))
    .map((item) => ({
      key: item.category_id ?? "uncategorized",
      name: item.category_id === null ? translate(language, "uncategorized") : item.category_name,
      amount: item.amount,
      value: Number(portfolioRatio(item.amount, total)),
      color: item.category_id === null ? uncategorizedColor : (categoryPalette[nextColor++] ?? otherCategoriesColor),
      item,
    }));
}

/** The donut's centre figure shrinks with its length instead of breaking mid-number. */
function donutFigureSize(text: string): string {
  if (text.length <= 14) return "var(--fs-row)";
  if (text.length <= 18) return "var(--fs-body)";
  return "var(--fs-caption)";
}

function CategorySkeleton() {
  const { t } = useTranslation();
  return (
    <div role="status" aria-label={t("loadingCategories")}>
      <div className="category-skeleton-donut">
        <Skeleton.Avatar active shape="circle" size={160} />
      </div>
      <Skeleton active title={false} paragraph={{ rows: 4 }} />
    </div>
  );
}

function Breakdown({
  data,
  period,
  direction,
  compared,
}: {
  data: CategoryBreakdown;
  period: Period;
  direction: CategoryDirection;
  compared: CategoryComparisonState;
}) {
  const { t, language, hidden } = useTranslation();
  const [active, setActive] = useState<string | null>(null);
  const navigate = useNavigate();
  const total = data.total ?? "0";

  const format = (value: string) => formatReportMoney(value, data.currency_code);
  const slices = toSlices(data.items, language, total);
  const linkFor = (slice: Slice) => transactionLink(period, direction, slice.item);

  const ready = compared.status === "ready" ? compared : null;
  // Spent on before and not now: worth a row, though it has no slice.
  const listed = new Set(data.items.map((item) => item.category_id));
  const gone = ready
    ? ready.previous.items
        .filter((item) => !listed.has(item.category_id) && ready.comparison.categories.get(item.category_id)?.kind === "down")
        .sort((a, b) => compareDecimals(b.amount, a.amount))
    : [];
  const changeOf = (id: string | null) => {
    if (compared.status === "none" || compared.status === "loading") return null;
    if (!ready) return <UnknownChange />;
    const change = ready.comparison.categories.get(id);
    // Listed for a movement still ahead of the cut: too early to call it a drop.
    const ahead = listed.has(id) && ready.windows.current.to !== period.to && (!change || isZeroDecimal(change.now));
    if (!change || ahead) return <UnknownChange />;
    return <CategoryChange change={change} currencyCode={data.currency_code} direction={direction} showPercent />;
  };
  const goneRows = ready && gone.map((item) => (
    <li key={item.category_id ?? "uncategorized"} data-gone="true">
      <Link to={transactionLink(ready.windows.previous, direction, item)}>
        <span className="category-breakdown-swatch" aria-hidden="true" />
        <span className="category-breakdown-name">
          {item.category_id === null ? t("uncategorized") : item.category_name}
        </span>
        <span className="category-breakdown-amount">
          <strong>{format("0.00")}</strong>
          <span>{hidden ? "••••" : percent(0, language)}</span>
        </span>
        {changeOf(item.category_id)}
      </Link>
    </li>
  ));
  const listLabel = t(direction === "outflow" ? "outflowCategories" : "inflowCategories");

  if (compareDecimals(total, "0") <= 0 || slices.length === 0) {
    return (
      <>
        {gone.length > 0 && <ComparisonNote state={compared} periodEnd={period.to} />}
        <div className="category-empty">
          <strong>{format("0.00")}</strong>
          <p>{t(direction === "outflow" ? "noOutflowsPeriod" : "noInflowsPeriod")}</p>
          {ready && gone.length > 0 && <CategoryChange change={ready.comparison.total} currencyCode={data.currency_code} direction={direction} />}
        </div>
        {gone.length > 0 && (
          <div data-compared>
            <ul className="category-breakdown-list" aria-label={listLabel}>{goneRows}</ul>
          </div>
        )}
      </>
    );
  }

  return (
    <>
      <ComparisonNote state={compared} periodEnd={period.to} />
      <div className="category-breakdown" data-compared={compared.status === "none" ? undefined : true}>
        <div className="category-donut">
          <div className="category-donut-total">
            <span>{t(direction === "outflow" ? "totalOutflows" : "totalInflows")}</span>
            <strong
              title={format(data.total ?? "0")}
              style={{ fontSize: donutFigureSize(format(data.total ?? "0")) }}
            >
              {format(data.total ?? "0")}
            </strong>
            {ready && <CategoryChange change={ready.comparison.total} currencyCode={data.currency_code} direction={direction} />}
          </div>
          {!hidden && (
            <svg
              viewBox="0 0 200 200"
              width="100%"
              height={200}
              role="img"
              aria-label={t(direction === "outflow" ? "outflowDistribution" : "inflowDistribution")}
            >
              {slices.map((slice, index) => {
                const start = slices.slice(0, index).reduce((sum, item) => sum + item.value, 0);
                const fraction = slice.value;
                // The gap shrinks with the slice, so the smallest ones still show.
                const arc = fraction - Math.min(0.003, fraction / 2);
                return (
                  <circle
                    key={slice.key}
                    cx={100}
                    cy={100}
                    r={82}
                    pathLength={1}
                    fill="none"
                    stroke={slice.color}
                    strokeWidth={22}
                    strokeDasharray={`${arc} ${1 - arc}`}
                    strokeDashoffset={-start}
                    transform="rotate(-90 100 100)"
                    opacity={active === null || active === slice.key ? 1 : 0.35}
                    style={{ cursor: "pointer" }}
                    onMouseEnter={() => setActive(slice.key)}
                    onMouseLeave={() => setActive(null)}
                    onClick={() => navigate(linkFor(slice))}
                  >
                    <title>
                      {slice.name}: {format(slice.amount)} · {hidden ? "••••" : percent(slice.value, language)}
                    </title>
                  </circle>
                );
              })}
            </svg>
          )}
        </div>
        <ul
          className="category-breakdown-list"
          aria-label={listLabel}
        >
          {slices.map((slice) => (
            <li key={slice.key} data-active={active === slice.key}>
              <Link
                to={linkFor(slice)}
                onFocus={() => setActive(slice.key)}
                onBlur={() => setActive(null)}
                onMouseEnter={() => setActive(slice.key)}
                onMouseLeave={() => setActive(null)}
              >
                <span className="category-breakdown-swatch" style={{ background: slice.color }} aria-hidden="true" />
                <span className="category-breakdown-name">{slice.name}</span>
                <span className="category-breakdown-amount">
                  <strong>{format(slice.amount)}</strong>
                  <span>{hidden ? "••••" : percent(slice.value, language)}</span>
                </span>
                {changeOf(slice.item.category_id)}
              </Link>
            </li>
          ))}
          {goneRows}
        </ul>
      </div>
    </>
  );
}

export function SpendingByCategoryCard({ period }: { period: Period }) {
  const { t, language } = useTranslation();
  const [direction, setDirection] = useState<CategoryDirection>("outflow");
  const { data, isLoading, error, refetch } = useCategoryBreakdown(period, direction);
  const compared = useCategoryComparison(period, direction, data?.currency_code);

  return (
    <Section
      title={t("byCategory")}
      trailing={
        <Link className="touch-link" to={transactionLink(period, direction)}>
          {t("viewTransactions")}
        </Link>
      }
    >
      <div className="page-tabs">
        <PageTabs
          label={t("movementType")}
          value={direction}
          onChange={setDirection}
          options={[
            { value: "outflow", label: t("outflows") },
            { value: "inflow", label: t("inflows") },
          ]}
        />
      </div>
      <div aria-live="polite" aria-busy={isLoading}>
        {isLoading ? (
          <CategorySkeleton />
        ) : error || !data ? (
          <UnavailableState onRetry={() => void refetch()}>{t("categoriesLoadError")}</UnavailableState>
        ) : data.total === null ? (
          <div role="status">
            <p>{data.reporting ? reportingLabel(data.reporting, language) : t("totalUnavailable")}</p>
            <ReportingDetails report={data.reporting} totals={data.totals} />
          </div>
        ) : (
          <ReportValuation valuation={data}>
            <ReportingDetails report={data.reporting} totals={data.totals} />
            <Breakdown
              key={`${period.from}-${period.to}-${direction}`}
              data={data}
              period={period}
              direction={direction}
              compared={compared}
            />
          </ReportValuation>
        )}
      </div>
    </Section>
  );
}

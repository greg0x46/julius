import type { CategoryComparisonState } from "../../hooks/useCategoryComparison";
import { useTranslation } from "../../i18n/context";
import type { CategoryDirection } from "../../api/contracts";
import { changePercent, type AmountChange, type DateWindow } from "../../presentation/categoryChanges";
import { formatDateOnly } from "../../presentation/dates";
import { formatReportMoney } from "../../presentation/money";
import { mask } from "../../presentation/privacy";
import { reportingLabel } from "../../presentation/reporting";
import { ReportingDetails } from "../shared/ReportingDetails";

/**
 * How an amount moved since the previous period. Only the arrow is coloured,
 * by whether the move helps: amber rather than red, because spending more is
 * not an error and red means trouble.
 */
export function CategoryChange({
  change,
  currencyCode,
  direction,
  showPercent = false,
}: {
  change: AmountChange;
  currencyCode: string;
  direction: CategoryDirection;
  showPercent?: boolean;
}) {
  const { t, language, hidden } = useTranslation();
  if (hidden) return <span className="category-change">{mask}</span>;
  const before = t("amountBefore", { amount: formatReportMoney(change.before, currencyCode) });
  const tone =
    change.kind === "up" || change.kind === "down"
      ? (change.kind === "up") === (direction === "inflow") ? "good" : "watch"
      : undefined;
  const percent = showPercent ? changePercent(change) : null;
  return (
    <span className="category-change" data-kind={change.kind} title={before}>
      {change.kind === "new" ? (
        t("categoryIsNew")
      ) : (
        <>
          <span className="category-change-symbol" data-tone={tone} aria-hidden="true">{{ up: "↑", down: "↓", stable: "≈" }[change.kind]}</span>
          <span className="visually-hidden">{t(({ up: "wentUp", down: "wentDown", stable: "aboutTheSame" } as const)[change.kind])}</span>
          {change.kind !== "stable" && <> {formatReportMoney(change.amount, currencyCode)}</>}
          {percent !== null && (
            <>
              {" "}
              <span className="category-change-percent">
                {new Intl.NumberFormat(language, { signDisplay: "exceptZero" }).format(percent)}%
              </span>
            </>
          )}
          <small> {before}</small>
        </>
      )}
    </span>
  );
}

/** The change is unknown; the note above the list says why. */
export function UnknownChange() {
  const { t } = useTranslation();
  return (
    <span className="category-change" title={t("noChangeInformation")}>
      <span aria-hidden="true">–</span>
      <span className="visually-hidden">{t("noChangeInformation")}</span>
    </span>
  );
}

/** What the change column compares, or why it is missing. */
export function ComparisonNote({ state, periodEnd }: { state: CategoryComparisonState; periodEnd: string | null }) {
  const { t, language } = useTranslation();
  if (state.status === "none") return null;
  const range = ({ from, to }: DateWindow) => `${formatDateOnly(from, language)} – ${formatDateOnly(to, language)}`;
  if (state.status === "error") {
    return (
      <div className="category-comparison-note" role="status">
        {t("comparisonLoadError")}{" "}
        <button type="button" className="simulate-trigger" onClick={state.retry}>{t("retry")}</button>
      </div>
    );
  }
  if (state.status === "no-history") {
    return (
      <div className="category-comparison-note">
        {t("historyTooShort", { previous: range(state.windows.previous), date: formatDateOnly(state.since, language) })}
      </div>
    );
  }
  if (state.status === "unvalued") {
    return state.missing.map(({ window, data }) => (
      <div className="category-comparison-note" role="status" key={window.from}>
        {t("comparisonUnavailable")} {range(window)}:{" "}
        {data.reporting ? reportingLabel(data.reporting, language) : t("totalUnavailable")}
        <ReportingDetails report={data.reporting} totals={data.totals} />
      </div>
    ));
  }
  const { current, previous } = state.windows;
  return (
    <div className="category-comparison-note">
      {current.to === periodEnd
        ? t("changeSince", { previous: range(previous) })
        : t("changeUntil", { date: formatDateOnly(current.to, language), previous: range(previous) })}
      {state.status === "ready" && <ReportingDetails report={state.previous.reporting} />}
    </div>
  );
}

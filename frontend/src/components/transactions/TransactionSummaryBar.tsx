import { useTranslation } from "../../i18n/context";
import { DownOutlined } from "../ui/icons";
import { useId, useState } from "react";

import { ReportingDetails } from "../shared/ReportingDetails";
import { reportingLabel, reportingTotals } from "../../presentation/reporting";
import type { CurrencyTotals, ReportingSummary } from "../../api/contracts";
import { formatReportMoney } from "../../presentation/money";
import { DataCardSummary } from "../layout/DataCard";
import { Money } from "../shared/Money";
import { useCompactScreen } from "../shared/useCompactScreen";

/** Consolidated query totals. Phones disclose the two flows on demand. */
export function TransactionSummaryBar({
  totals,
  reporting,
  busy,
}: {
  totals: CurrencyTotals[];
  reporting?: ReportingSummary;
  busy?: boolean;
}) {
  const { t, language } = useTranslation();
  const compact = useCompactScreen();
  const [expanded, setExpanded] = useState(false);
  const brl = reportingTotals(reporting, totals);
  const showDetails = !compact || expanded;
  const detailsId = useId();

  return (
    <DataCardSummary
      label={t("financialSummary")}
      busy={busy}
      note={showDetails ? t("financialSummaryHint") : undefined}
    >
      <div className={`transaction-summary-bar ${expanded ? "is-expanded" : ""}`}>
        <p className="transaction-summary-line">
          <span className="transaction-summary-figure transaction-summary-result">
            <span className="transaction-summary-label">{t("result")}</span>
            {brl ? <Money value={brl.balance} currencyCode={brl.currency_code} report tone="result" className="transaction-summary-value" /> : <span role="status">{reporting ? reportingLabel(reporting, language) : t("totalUnavailable")}</span>}
          </span>
          {!compact && brl && (
            <>
              <span className="transaction-summary-figure">
                <span className="transaction-summary-label">{t("inflows")}</span>
                <span className="transaction-summary-value">{formatReportMoney(brl.inflow, brl.currency_code)}</span>
              </span>
              <span className="transaction-summary-figure">
                <span className="transaction-summary-label">{t("outflows")}</span>
                <span className="transaction-summary-value">{formatReportMoney(brl.outflow, brl.currency_code)}</span>
              </span>
            </>
          )}
        </p>

        {compact && (
          <button
            type="button"
            className="transaction-summary-toggle"
            aria-expanded={expanded}
            aria-controls={expanded ? detailsId : undefined}
            aria-label={expanded ? t("hideSummary") : t("showSummary")}
            onClick={() => setExpanded((value) => !value)}
          >
            <DownOutlined aria-hidden="true" />
          </button>
        )}

        {compact && expanded && brl && (
          <dl id={detailsId} className="transaction-summary-details">
            <div>
              <dt>{t("inflows")}</dt>
              <dd>{formatReportMoney(brl.inflow, brl.currency_code)}</dd>
            </div>
            <div>
              <dt>{t("outflows")}</dt>
              <dd>{formatReportMoney(brl.outflow, brl.currency_code)}</dd>
            </div>
          </dl>
        )}
      </div>
      <ReportingDetails report={reporting} totals={totals} />
    </DataCardSummary>
  );
}

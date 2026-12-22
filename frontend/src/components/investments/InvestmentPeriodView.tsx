import { formatDateOnly } from "../../presentation/dates";
import type { ReactNode } from "react";
import { Allocation, Composition, Performance } from "./PortfolioInsights";
import type { InvestmentAccountsScope } from "./InvestmentAccountsDrawer";
import { useTranslation } from "../../i18n/context";
import { Alert, Button, Skeleton, Switch } from "../ui";
import { useMemo, useState } from "react";

import type {
  InvestmentOperation,
  InvestmentPeriodGroup,
  InvestmentPeriodGrouping,
  InvestmentPeriodPosition,
  InvestmentPosition,
} from "../../api/contracts";
import { useInvestmentPortfolioPeriod } from "../../hooks/useInvestmentPortfolioPeriod";
import type { PeriodRequest } from "../../presentation/investmentPeriod";
import { problemMessage } from "../../presentation/reporting";
import { UnavailableState } from "../AsyncState";
import { EmptyState, ListToolbar, SearchField, Section } from "../layout";
import { ReportValuation } from "../shared/ReportValuation";
import type { RecordMenuItem } from "../shared/RecordMenu";
import { InvestmentPeriodSummary } from "./InvestmentPeriodSummary";
import { InvestmentPositionsPeriod } from "./InvestmentPositionsPeriod";

/**
 * The period view of the book: the backend's summary and positions for the
 * chosen window, subtotaled by the grouping picked on the list. Search
 * and the closed switch only choose which rows are listed, never what a total
 * is.
 */
export function InvestmentPeriodView({
  view,
  grouping,
  open,
  operations,
  request,
  groupBy,
  workspacePositions,
  onNewPosition,
  positionMenu,
  groupMenu,
}: {
  view: "portfolio" | "performance" | "allocation";
  grouping: ReactNode;
  open: (scope: InvestmentAccountsScope) => void;
  operations: InvestmentOperation[];
  /** Null when the chosen period has not started yet. */
  request: PeriodRequest | null;
  /** How the list is subtotaled; chosen on the list. */
  groupBy: InvestmentPeriodGrouping;
  workspacePositions: InvestmentPosition[];
  onNewPosition: () => void;
  positionMenu: (position: InvestmentPosition | undefined) => RecordMenuItem[];
  groupMenu: (group: InvestmentPeriodGroup) => RecordMenuItem[];
}) {
  const { t, language } = useTranslation();
  const [search, setSearch] = useState("");
  const [showClosed, setShowClosed] = useState(false);
  const query = useInvestmentPortfolioPeriod(request, groupBy);
  const data = request === null || (view !== "portfolio" && query.isPlaceholderData) ? undefined : query.data;
  const byId = useMemo(
    () => new Map(workspacePositions.map((position) => [position.id, position])),
    [workspacePositions],
  );
  const allPositions = useMemo(() => data?.groups.flatMap((group) => group.positions) ?? [], [data]);

  if (request === null) {
    return (
      <Section title={t("positions")}>
        <EmptyState title={t("periodNotStarted")} hint={t("periodNotStartedHint")} />
      </Section>
    );
  }

  const updating = query.isFetching;
  const href = (position: InvestmentPeriodPosition) => {
    const linked = byId.get(position.id)?.linked_investment_id;
    return linked ? `/investimentos/${linked}` : null;
  };

  return (
    <>
      {(query.isPending || (query.isPlaceholderData && !data)) && (
        <div className="section" role="status" aria-label={t("loadingInvestments")}>
          <div className="section-body">
            <Skeleton active paragraph={{ rows: 5 }} />
          </div>
        </div>
      )}
      {query.isError && !data && (
        <UnavailableState onRetry={() => void query.refetch()}>
          {problemMessage(query.error) ?? t("investmentPeriodError")}
        </UnavailableState>
      )}
      {query.isError && data && (
        <Alert
          type="warning"
          showIcon
          message={t("possiblyStaleData")}
          description={<Button onClick={() => void query.refetch()}>{t("retry")}</Button>}
          style={{ marginBottom: 16 }}
        />
      )}
      {data && (
        <ReportValuation valuation={data}>
          {view !== "portfolio" && data.to_clamped && (
            <p role="status">{t("periodClamped", { date: formatDateOnly(data.to, language) })}</p>
          )}
          {view === "portfolio" ? (
            <>
              <InvestmentPeriodSummary data={data} positions={allPositions} updating={updating} />
              {data.group_by !== "none" && <Composition data={data} />}
              <Section title={t("positions")} trailing={grouping} className="investment-positions-section">
                <ListToolbar
                  label={t("positionControls")}
                  start={
                    <SearchField
                      id="investment-search"
                      label={t("searchAsset")}
                      placeholder={t("nameOrTicker")}
                      value={search}
                      onChange={setSearch}
                    />
                  }
                  end={
                    <label className="list-toolbar-switch">
                      <Switch size="small" checked={showClosed} onChange={setShowClosed} />
                      <span>{t("showClosed")}</span>
                    </label>
                  }
                />
                <div
                  aria-busy={updating}
                  className={updating ? "investment-results is-updating" : "investment-results"}
                >
                  <InvestmentPositionsPeriod
                    data={data}
                    search={search}
                    showClosed={showClosed}
                    hrefOf={href}
                    positionMenu={(position) => positionMenu(byId.get(position.id))}
                    groupMenu={groupMenu}
                    empty={
                      <EmptyState
                        title={t("noPositionsInPeriod")}
                        hint={t("noPositionsInPeriodHint")}
                        action={<Button onClick={onNewPosition}>{t("newPosition")}</Button>}
                      />
                    }
                  />
                </div>
              </Section>
            </>
          ) : !allPositions.length ? (
            <EmptyState title={t("noPositionsInPeriod")} hint={t("noPositionsInPeriodHint")} />
          ) : view === "performance" ? (
            <Performance data={data} operations={operations} open={open} />
          ) : (
            <>
              {grouping}
              <Allocation key={data.group_by + data.from + data.to} data={data} open={open} />
            </>
          )}
        </ReportValuation>
      )}
    </>
  );
}

import { useTranslation } from "../i18n/context";
import { DailyAllowanceCard } from "../components/home/DailyAllowanceCard";
import { MonthBalancesCard } from "../components/home/MonthBalancesCard";
import { NegativeBalanceAlert } from "../components/home/NegativeBalanceAlert";
import { NetWorthSummaryCard } from "../components/home/NetWorthSummaryCard";
import { PrimaryGoalCard } from "../components/home/PrimaryGoalCard";
import { TotalOwedCard } from "../components/home/TotalOwedCard";
import { ProjectionSummaryCard } from "../components/home/ProjectionSummaryCard";
import { SpendingByCategoryCard } from "../components/home/SpendingByCategoryCard";
import { PeriodBalanceCard } from "../components/home/PeriodBalanceCard";

import { PeriodNavigator } from "../components/filters/PeriodNavigator";
import { Page } from "../components/layout";
import { usePeriod } from "../hooks/usePeriod";

import { useToday } from "../hooks/useToday";
import { Recent, Upcoming } from "../components/home/CashActivity";

export function HomePage() {
  const { t, language } = useTranslation();
  const today = useToday();
  const period = { from: today.format("YYYY-MM") + "-01", to: today.endOf("month").format("YYYY-MM-DD") };
  return (
    <Page
      title={t("todayView")} className="today-page"
      context={
        <time dateTime={today.format("YYYY-MM-DD")}>
          {today.toDate().toLocaleDateString(language, { weekday: "long", day: "numeric", month: "long" })}
        </time>
      }
    >
      <div className="dashboard-layout today-grid">
        <div className="dashboard-area-top home-summary section">
          <DailyAllowanceCard />
          <MonthBalancesCard />
        </div>
        <div className="dashboard-area-alert">
          <NegativeBalanceAlert period={period} />
        </div>
        <div className="today-column today-main">
          <ProjectionSummaryCard period={period} />
          <div className="recent-area"><Recent /></div>
        </div>
        <div className="today-column today-side">
          <div className="upcoming-area"><Upcoming /></div>
          <PrimaryGoalCard />
          <NetWorthSummaryCard />
          <TotalOwedCard />
        </div>
      </div>
    </Page>
  );
}

export function AnalysisPage() {
  const { t } = useTranslation();
  const { period, setPeriod, presets } = usePeriod();
  return (
    <Page
      title={t("analysisView")}
      compactMobileHeader
      context={
        <PeriodNavigator
          id="home-period"
          value={[period.from, period.to]}
          presets={presets}
          onChange={setPeriod}
          reset={{ preset: "this-month", label: t("thisMonth") }}
          bare
        />
      }
    >
      <div className="analysis-stack">
        <div className="section">
          <PeriodBalanceCard period={period} />
        </div>
        <div className="analysis-categories">
          <SpendingByCategoryCard key={period.from + "-" + period.to} period={period} inspect />
        </div>
        <NegativeBalanceAlert period={period} />
        <ProjectionSummaryCard period={period} analysis />
      </div>
    </Page>
  );
}

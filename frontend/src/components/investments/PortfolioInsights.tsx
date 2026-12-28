import { useState } from "react";
import { useQueries } from "@tanstack/react-query";
import type {
  InvestmentOperation,
  InvestmentPeriod,
  InvestmentPeriodGroup,
  InvestmentPeriodPosition,
} from "../../api/contracts";
import { getInvestmentPeriod } from "../../api/investmentPortfolio";
import { queryKeys } from "../../api/queryKeys";
import { useTranslation } from "../../i18n/context";
import { calendar } from "../../presentation/calendar";
import { categoryPalette } from "../../presentation/chartColors";
import { formatDayMonth, formatDateOnly } from "../../presentation/dates";
import { compareDecimals, isPositiveDecimal, portfolioRatio, subtractDecimals } from "../../presentation/decimal";
import {
  formatRatioPercent,
  investmentClassName,
  investmentUnavailable,
} from "../../presentation/investmentPeriod";
import { investmentOperationKindName } from "../../presentation/investmentWorkspaceLabels";
import { PageTabs, Section } from "../layout";
import { Money } from "../shared/Money";
import { Skeleton } from "../ui";
import { ExclamationCircleOutlined, InfoCircleOutlined } from "../ui/icons";
import { LinePlot } from "../ui/LinePlot";
import type { InvestmentAccountsScope } from "./InvestmentAccountsDrawer";
import { InvestmentHint } from "./InvestmentHint";
import { InvestmentYieldValue } from "./InvestmentYieldValue";

type Props = {
  data: InvestmentPeriod;
  operations: InvestmentOperation[];
  open: (scope: InvestmentAccountsScope) => void;
};

function color(index: number) {
  return categoryPalette[index % categoryPalette.length];
}

export function Composition({
  data,
  select,
  selected,
}: {
  data: InvestmentPeriod;
  select?: (key: string) => void;
  selected?: string | null;
}) {
  const { language, hidden } = useTranslation();
  const groups = data.groups;
  const name = (g: InvestmentPeriodGroup) =>
    g.asset_class ? investmentClassName(g.asset_class, language) : g.label;
  const drawable =
    !hidden && isPositiveDecimal(data.totals.end_value) && groups.every((group) => !group.share?.startsWith("-"));
  if (!select)
    return (
      <div className="composition">
        {drawable && (
          <div className="composition-track" aria-hidden="true">
            {groups.map(
              (group, i) =>
                group.share &&
                isPositiveDecimal(group.share) && (
                  <span key={group.key} style={{ flex: group.share, background: color(i) }} />
                ),
            )}
          </div>
        )}
        <div className="legend">
          {groups.map((group, i) => (
            <span key={group.key}>
              <i style={{ background: color(i) }} />
              {name(group)} · {group.share ? formatRatioPercent(group.share, { language }) : "—"}
            </span>
          ))}
        </div>
      </div>
    );
  const stops = groups.map((group, i) => {
    const start = groups.slice(0, i).reduce((sum, g) => sum + Number(g.share), 0);
    return `${color(i)} ${start}turn ${start + Number(group.share)}turn`;
  });
  return (
    <>
      {drawable && stops.length > 0 && (
        <div
          className="weight-ring"
          aria-hidden="true"
          style={{ background: `conic-gradient(${stops.join(",")})` }}
        >
          <span>
            <Money value={data.totals.end_value} tone="balance" />
          </span>
        </div>
      )}
      {groups.map((group, i) => (
        <button
          type="button"
          className="figure-row"
          key={group.key}
          aria-pressed={selected === group.key}
          onClick={() => select(group.key)}
        >
          <span>
            <i style={{ background: color(i) }} />
            {name(group)}
            <small>
              <Money value={group.totals.end_value} tone="balance" />
            </small>
          </span>
          <strong>{group.share ? formatRatioPercent(group.share, { language }) : "—"}</strong>
        </button>
      ))}
    </>
  );
}

function positionOrder(a: InvestmentPeriodPosition, b: InvestmentPeriodPosition) {
  if (a.end_value === null) return b.end_value === null ? 0 : 1;
  return b.end_value === null ? -1 : compareDecimals(b.end_value, a.end_value);
}

function partial(data: InvestmentPeriod) {
  return data.totals.partial || data.totals.positions_partial_start > 0;
}

export function Allocation({ data, open }: Omit<Props, "operations">) {
  const { t, language, hidden } = useTranslation();
  const [focus, setFocus] = useState<string | null>(null);
  const selected = data.groups.find((group) => group.key === focus);
  const rows = (selected ? [...selected.positions] : data.groups.flatMap((group) => group.positions)).sort(
    positionOrder,
  );
  const pct = (ratio: string | null) => (ratio === null ? "—" : formatRatioPercent(ratio, { language }));
  return (
    <div className="insights">
      <Section title={t("distributionView")}>
        <Composition data={data} selected={focus} select={(key) => setFocus(key === focus ? null : key)} />
      </Section>
      <Section title={t("assetWeight")}>
        <p>
          {t("allocationBase")} · <Money value={data.totals.end_value} tone="balance" />
        </p>
        {rows.map((row) => (
          <button
            type="button"
            className="figure-row"
            key={row.id}
            onClick={() => open({ accountId: row.account_id, positionId: row.id })}
          >
            <span>
              {row.name}
              <small>
                {row.unavailable_reason
                  ? investmentUnavailable(row.unavailable_reason, language).short
                  : row.account_name}
              </small>
            </span>
            <span>
              {row.end_value !== null && <Money value={row.end_value} tone="balance" />}
              <small>{pct(row.share)}</small>
              {!hidden && row.share && (
                <span
                  className="asset-bar"
                  style={{ width: `${Math.min(100, Math.max(0, Number(row.share) * 100))}%` }}
                />
              )}
            </span>
          </button>
        ))}
      </Section>
      <Section title={t("weightChange")} className="full">
        <p>
          {data.from && t("beforeDate", { date: formatDateOnly(data.from, language) })}{" "}
          <Money value={data.totals.start_value} tone="neutral" /> → {formatDateOnly(data.to, language)}{" "}
          <Money value={data.totals.end_value} tone="neutral" />
        </p>
        {partial(data) ? (
          <p>{t("partialView")}</p>
        ) : (
          data.groups.map((group) => {
            const start = portfolioRatio(group.totals.start_value, data.totals.start_value);
            const end = group.share;
            const delta =
              start && end
                ? formatRatioPercent(subtractDecimals(end, start), { signed: true, language }).replace(
                    "%",
                    " p.p.",
                  )
                : "—";
            return (
              <div key={group.key} className="figure-row">
                <span>
                  {group.asset_class ? investmentClassName(group.asset_class, language) : group.label}
                  <small>
                    {pct(start)} → {pct(end)}
                  </small>
                </span>
                <strong>{delta}</strong>
              </div>
            );
          })
        )}
      </Section>
    </div>
  );
}

const positionsOf = (data: InvestmentPeriod) => data.groups.flatMap((group) => group.positions);

/** Names of positions, repeated names once with their count. */
function assetNames(positions: InvestmentPeriodPosition[]): string[] {
  const counts = new Map<string, number>();
  for (const { name } of positions) counts.set(name, (counts.get(name) ?? 0) + 1);
  return [...counts].map(([name, count]) => (count > 1 ? `${name} (${count}×)` : name));
}

/** Sold with an unknown result: worth zero, and left out of the yield of every date since. */
const isResultUnknown = (position: InvestmentPeriodPosition) =>
  position.closed_as_of_to &&
  position.unavailable_reason !== null &&
  position.unavailable_reason !== "cambio_indisponivel";

type Metric = "yield" | "end_value";

/** Without the metric other dates have. Sold, its balance is zero at any rate, but its yield needs that date's. */
const isUnvalued = (position: InvestmentPeriodPosition, metric: Metric) =>
  position.unavailable_reason !== null &&
  (metric === "end_value" ? !position.closed_as_of_to : !isResultUnknown(position));

/** A snapshot missing a figure other dates have, so its sums do not compare with theirs. */
const incomparable = (data: InvestmentPeriod, metric: Metric) =>
  data.totals.partial && positionsOf(data).some((p) => isUnvalued(p, metric));

/** Positions first valued after the period opened, with that day; repeated ones once with their count. */
function lateStarts(data: InvestmentPeriod) {
  const starts = new Map<string, { name: string; date: string; count: number }>();
  for (const { name, partial_start, opening_on } of positionsOf(data)) {
    if (!partial_start || opening_on === null) continue;
    const key = `${opening_on} ${name}`;
    starts.set(key, { name, date: opening_on, count: (starts.get(key)?.count ?? 0) + 1 });
  }
  return [...starts].map(([key, start]) => ({ key, ...start }));
}

/** What qualifies the plot, behind an icon: a warning when something is estimated, left out or missing. */
function ChartNotes({ notes, gaps, gapsTitle }: { notes: string[]; gaps: string[]; gapsTitle: string }) {
  const { t } = useTranslation();
  const lines = [...notes, ...(gaps.length > 0 ? [gapsTitle, ...gaps] : [])];
  const Icon = lines.length > 0 ? ExclamationCircleOutlined : InfoCircleOutlined;
  return (
    <InvestmentHint
      label={`${t("chartNotes")}: ${[t("sampledView"), ...lines].join(" ")}`}
      content={
        <>
          <p>{t("sampledView")}</p>
          {notes.map((note) => (
            <p key={note}>{note}</p>
          ))}
          {gaps.length > 0 && (
            <>
              <p>{gapsTitle}</p>
              <ul>
                {gaps.map((gap) => (
                  <li key={gap}>{gap}</li>
                ))}
              </ul>
            </>
          )}
        </>
      }
    >
      <Icon className={`investment-summary-info${lines.length > 0 ? " investment-summary-info-warning" : ""}`} />
    </InvestmentHint>
  );
}

function Trend({ data }: { data: InvestmentPeriod }) {
  const { t, language, hidden } = useTranslation();
  const [metric, setMetric] = useState<Metric>("yield");
  const start = data.from && calendar(data.from);
  const days = start ? calendar(data.to).diff(start, "day") : 0;
  const count = Math.min(8, Math.max(days, 0));
  const dates = Array.from({ length: count }, (_, i) =>
    calendar(data.from!)
      .add(Math.floor((days * i) / count), "day")
      .format("YYYY-MM-DD"),
  );
  const samples = useQueries({
    queries: dates.map((to) => {
      const params = { from: data.from, to, groupBy: data.group_by, source: null };
      return {
        queryKey: queryKeys.investmentPeriodFor(params),
        queryFn: ({ signal }: { signal: AbortSignal }) => getInvestmentPeriod(params, signal),
        enabled: !hidden && !incomparable(data, metric),
        retry: false,
      };
    }),
  });
  const values = samples.map(({ data: sample }, i) =>
    sample && sample.to === dates[i] && sample.currency_code === data.currency_code && !incomparable(sample, metric)
      ? sample.totals[metric]
      : null,
  );
  /** Why a date has no point; null when it has one. */
  const missing = samples.map(({ data: sample }, i) => {
    if (values[i] !== null) return null;
    const assets = sample ? assetNames(positionsOf(sample).filter((p) => isUnvalued(p, metric))) : [];
    return assets.length > 0 ? t("noValueFor", { assets: assets.join(", ") }) : t("sampleUnavailable");
  });
  // One entry per position, whichever dates it was estimated on.
  const plotted = [data, ...samples.flatMap(({ data: sample }, i) => (sample && values[i] !== null ? [sample] : []))];
  const estimated = assetNames([
    ...new Map(plotted.flatMap(positionsOf).filter((p) => (metric === "yield" ? p.estimated : p.end_estimated)).map((p) => [p.id, p])).values(),
  ]);
  const unknown = positionsOf(data).filter(isResultUnknown);
  const unpriced = assetNames(unknown.filter((p) => p.unavailable_reason === "saldo_indisponivel"));
  const unrecorded = assetNames(unknown.filter((p) => p.unavailable_reason !== "saldo_indisponivel"));
  dates.push(data.to);
  values.push(data.totals[metric]);
  const known = values.flatMap((value, i) => (value === null ? [] : [i]));
  const bridged = known.some((index, i) => i > 0 && index - known[i - 1] > 1);
  const title = t(metric === "yield" ? "gainTrend" : "balanceTrend");
  const blocked = incomparable(data, metric);
  const pending = samples.some((sample) => sample.isPending);
  const notes = [
    ...(metric === "yield"
      ? [
          ...lateStarts(data).map(({ name, date, count: repeated }) =>
            t("lateStart", {
              asset: repeated > 1 ? `${name} (${repeated}×)` : name,
              date: formatDateOnly(date, language),
            }),
          ),
          ...(unpriced.length > 0 ? [t("resultUnpriced", { assets: unpriced.join(", ") })] : []),
          ...(unrecorded.length > 0 ? [t("resultUnrecorded", { assets: unrecorded.join(", ") })] : []),
        ]
      : []),
    ...(estimated.length > 0 ? [t("estimatedSeries", { assets: estimated.join(", ") })] : []),
  ];
  const gaps = missing.flatMap((reason, i) =>
    reason === null ? [] : [`${formatDateOnly(dates[i], language)} · ${reason}`],
  );
  return (
    <Section
      title={title}
      trailing={
        !hidden && !blocked && !pending && count > 0 ? (
          <ChartNotes notes={notes} gaps={gaps} gapsTitle={t(bridged ? "seriesBridged" : "seriesMissing")} />
        ) : undefined
      }
    >
      <PageTabs
        label={t("performanceTab")}
        value={metric}
        onChange={setMetric}
        options={[
          { value: "yield", label: t("investmentYield") },
          { value: "end_value", label: t("balanceLabel") },
        ]}
      />
      {hidden ? (
        "••••"
      ) : blocked ? (
        <p>{t("partialView")}</p>
      ) : pending ? (
        <Skeleton active />
      ) : (
        <>
          {known.length < 2 && !samples.some((sample) => sample.isError) && <p>{t("seriesGap")}</p>}
          {count > 0 && (
            <LinePlot
              dates={dates}
              height={245}
              label={title}
              formatDate={(date) => formatDayMonth(date, language)}
              series={[{ key: metric, label: title, color: "var(--color-primary)", values, bridgeGaps: true }]}
              tooltip={(i) =>
                values[i] !== null ? (
                  <Money value={values[i]} tone={metric === "yield" ? "result" : "balance"} />
                ) : (
                  missing[i]
                )
              }
            />
          )}
        </>
      )}
    </Section>
  );
}

export function Performance({ data, operations, open }: Props) {
  const { t, language } = useTranslation();
  const { totals } = data;
  const rows = data.groups
    .flatMap((group) => group.positions)
    .sort((a, b) =>
      a.yield === null ? (b.yield === null ? 0 : 1) : b.yield === null ? -1 : compareDecimals(b.yield, a.yield),
    );
  const peak = rows.reduce((max, row) => {
    const magnitude = row.yield?.replace(/^-/, "") ?? "0";
    return compareDecimals(magnitude, max) > 0 ? magnitude : max;
  }, "0");
  const activity = operations
    .filter((op) => (!data.from || op.occurred_on >= data.from) && op.occurred_on <= data.to)
    .sort((a, b) => b.occurred_on.localeCompare(a.occurred_on));
  return (
    <div className="insights">
      <Trend data={data} />
      <Section title={t("changePortfolio")}>
        <div className="figure-row">
          {t("startValue")}
          <Money value={totals.start_value} tone="balance" />
        </div>
        <div className="figure-row">
          {t("netFunding")}
          <Money value={subtractDecimals(totals.contributions, totals.withdrawals)} tone="result" />
        </div>
        <div className="figure-row">
          {t("investmentYield")}
          <InvestmentYieldValue gain={totals.yield} rate={totals.yield_rate} />
        </div>
        <div className="figure-row">
          {t("changePortfolio")}
          <Money value={subtractDecimals(totals.end_value, totals.start_value)} tone="result" />
        </div>
        <div className="figure-row">
          {t("portfolioOn", { date: formatDateOnly(data.to, language) })}
          <Money value={totals.end_value} tone="balance" />
        </div>
      </Section>
      <Section title={t("gainByAsset")}>
        {rows.map((row) => (
          <button
            type="button"
            key={row.id}
            className="figure-row"
            onClick={() => open({ accountId: row.account_id, positionId: row.id })}
          >
            <span className="contribution-name">
              {row.name}
              <small>{row.account_name}</small>
              {row.yield !== null && (
                <span
                  className="asset-bar"
                  style={{
                    background: row.yield.startsWith("-") ? "var(--color-danger)" : "var(--color-success)",
                    width: `${Number(portfolioRatio(row.yield.replace(/^-/, ""), peak)) * 100}%`,
                  }}
                />
              )}
            </span>
            {row.yield !== null ? (
              <InvestmentYieldValue gain={row.yield} rate={row.yield_rate} />
            ) : row.unavailable_reason ? (
              investmentUnavailable(row.unavailable_reason, language).short
            ) : (
              "—"
            )}
          </button>
        ))}
      </Section>
      <Section title={t("periodActivity")}>
        {!activity.length && t("noActivityView")}
        <div className="activity-scroll">
          {activity.map((op) => (
            <button
              className="figure-row"
              key={op.id}
              type="button"
              onClick={() => open({ accountId: op.account_id, positionId: op.position_id })}
            >
              <span>
                {rows.find((row) => row.id === op.position_id)?.name ??
                  investmentOperationKindName(op.kind, language)}
                <small>
                  {formatDateOnly(op.occurred_on, language)} · {investmentOperationKindName(op.kind, language)}
                </small>
              </span>
              <Money value={op.amount} currencyCode="BRL" tone="neutral" />
            </button>
          ))}
        </div>
      </Section>
    </div>
  );
}

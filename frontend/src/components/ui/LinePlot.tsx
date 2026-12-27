import { useTranslation } from "../../i18n/context";
import { formatDateOnly } from "../../presentation/dates";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { formatAxisMoney } from "../../presentation/chartAxis";
import { yAxisWidth } from "../../presentation/chartAxisWidth";
import { balanceChartColor } from "../../presentation/chartColors";

export interface PlotSeries {
  key: string;
  label: string;
  color: string;
  dashed?: string;
  step?: boolean;
  /** Joins the known points around a gap with a dashed line. */
  bridgeGaps?: boolean;
  values: (string | null | undefined)[];
}
/** A named point on the curve: a dated event (`event`) or the first negative day (`negative`). */
export interface PlotMarker {
  date: string;
  value: string;
  label: string;
  tone: "event" | "negative";
}
interface LinePlotProps {
  dates: string[];
  series: PlotSeries[];
  height: number;
  formatDate: (date: string) => string;
  tooltip: (index: number) => ReactNode;
  onSelect?: (index: number) => void;
  /** Hides the day action for points `onSelect` would ignore. */
  canSelect?: (index: number) => boolean;
  referenceDate?: string;
  lowest?: { date: string; value: string };
  markers?: PlotMarker[];
  label: string;
}
export function LinePlot({
  dates,
  series,
  height,
  formatDate,
  tooltip,
  onSelect,
  canSelect,
  referenceDate,
  lowest,
  markers = [],
  label,
}: LinePlotProps) {
  const { t, language, hidden } = useTranslation();
  const [selectedDate, setSelectedDate] = useState<string | null>(null);
  const selectedIndex = selectedDate == null ? -1 : dates.indexOf(selectedDate);
  const selected = selectedIndex >= 0 ? selectedIndex : null;
  const container = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(800);
  useEffect(() => {
    const element = container.current;
    if (!element) return;
    const update = () => {
      const measured = element.getBoundingClientRect().width;
      if (measured > 0) setWidth(Math.max(280, measured));
    };
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, [hidden]);
  if (hidden) return <p>••••</p>;
  const values = series
    .flatMap((line) => line.values.filter((value) => value != null).map(Number))
    .filter(Number.isFinite);
  const min = Math.min(0, ...values);
  const max = Math.max(0, ...values);
  const span = max - min || 1;
  const left = yAxisWidth(values, language);
  const right = 20;
  const top = 28;
  const bottom = height - 32;
  const x = (index: number) =>
    dates.length <= 1
      ? (left + width - right) / 2
      : left + (index / (dates.length - 1)) * (width - left - right);
  const y = (value: number) => bottom - ((value - min) / span) * (bottom - top);
  const pathFor = (line: PlotSeries) => {
    let connected = false;
    return line.values
      .map((value, index) => {
        if (value == null || !Number.isFinite(Number(value))) {
          connected = false;
          return "";
        }
        const command = connected
          ? line.step
            ? `H${x(index)}V${y(Number(value))}`
            : `L${x(index)},${y(Number(value))}`
          : `M${x(index)},${y(Number(value))}`;
        connected = true;
        return command;
      })
      .join(" ");
  };
  const bridgesFor = (line: PlotSeries) => {
    let last = -1;
    return line.values
      .map((value, index) => {
        if (value == null || !Number.isFinite(Number(value))) return "";
        const from = last;
        last = index;
        return from >= 0 && index - from > 1
          ? `M${x(from)},${y(Number(line.values[from]))}L${x(index)},${y(Number(value))}`
          : "";
      })
      .join("");
  };
  const tickEvery = Math.max(
    1,
    Math.ceil(dates.length / Math.max(2, Math.floor(width / 120))),
  );
  const refIndex = referenceDate ? dates.indexOf(referenceDate) : -1;
  const lowIndex = lowest ? dates.indexOf(lowest.date) : -1;
  return (
    <div ref={container} className="ui-line-plot">
      <svg
        role="img"
        aria-label={label}
        viewBox={`0 0 ${width} ${height}`}
        width="100%"
        height={height}
        onPointerLeave={() => setSelectedDate(null)}
      >
        {Array.from({ length: 5 }, (_, index) => {
          const value = min + (span * index) / 4;
          return (
            <g key={index}>
              <line
                x1={left}
                x2={width - right}
                y1={y(value)}
                y2={y(value)}
                stroke={balanceChartColor.grid}
              />
              <text
                x={left - 8}
                y={y(value)}
                textAnchor="end"
                dominantBaseline="middle"
                style={{ fontSize: "var(--fs-caption)" }}
                fill={balanceChartColor.axis}
              >
                {formatAxisMoney(value, language)}
              </text>
            </g>
          );
        })}
        <line
          x1={left}
          x2={width - right}
          y1={y(0)}
          y2={y(0)}
          stroke={balanceChartColor.lowest}
          opacity={0.5}
        />
        {dates.map((date, index) =>
          index === dates.length - 1 || (index % tickEvery === 0 && dates.length - 1 - index >= tickEvery / 2) ? (
            <text
              key={date}
              x={x(index)}
              y={height - 8}
              textAnchor="middle"
              style={{ fontSize: "var(--fs-caption)" }}
              fill={balanceChartColor.axis}
            >
              {formatDate(date)}
            </text>
          ) : null,
        )}
        {refIndex >= 0 && (
          <g>
            <line
              x1={x(refIndex)}
              x2={x(refIndex)}
              y1={top}
              y2={bottom}
              stroke={balanceChartColor.axis}
              strokeDasharray="2 3"
            />
            <text x={x(refIndex)} y={16} style={{ fontSize: "var(--fs-caption)" }} textAnchor="middle" fill={balanceChartColor.axis}>
              {t("today")}
            </text>
          </g>
        )}
        {series.map((line) => (
          <g key={line.key}>
            <path
              data-series={line.key}
              d={pathFor(line)}
              fill="none"
              stroke={line.color}
              strokeWidth={2}
              strokeDasharray={line.dashed}
            />
            {line.bridgeGaps && (
              <path
                data-bridge={line.key}
                d={bridgesFor(line)}
                fill="none"
                stroke={line.color}
                strokeWidth={2}
                strokeDasharray="4 4"
                opacity={0.6}
              />
            )}
            {line.values.map((value, index) =>
              value != null &&
              (dates.length === 1 ||
                (line.values[index - 1] == null &&
                  line.values[index + 1] == null)) ? (
                <circle
                  key={index}
                  cx={x(index)}
                  cy={y(Number(value))}
                  r={3}
                  fill={line.color}
                />
              ) : null,
            )}
          </g>
        ))}
        {lowest && lowIndex >= 0 && (
          <circle
            cx={x(lowIndex)}
            cy={y(Number(lowest.value))}
            r={5}
            fill={balanceChartColor.lowest}
            stroke="var(--color-surface)"
            strokeWidth={2}
          />
        )}
        {markers.map((marker) => {
          const index = dates.indexOf(marker.date);
          if (index < 0) return null;
          const negative = marker.tone === "negative";
          const cx = x(index);
          const cy = y(Number(marker.value));
          // A label centred on a dot near the right edge would leave the plot: hang it to the dot's left instead.
          const nearEnd = index > dates.length * 0.6;
          return (
            <g key={`${marker.tone}-${marker.date}-${marker.label}`} className="ui-line-plot-marker">
              <circle
                cx={cx}
                cy={cy}
                r={negative ? 6 : 4}
                fill={negative ? balanceChartColor.lowest : "var(--color-surface)"}
                stroke={negative ? "var(--color-surface)" : balanceChartColor.projected}
                strokeWidth={2}
              />
              <text
                x={nearEnd ? cx - 10 : cx}
                y={nearEnd ? cy : negative ? cy + 18 : cy - 10}
                textAnchor={nearEnd ? "end" : "middle"}
                dominantBaseline={nearEnd ? "middle" : undefined}
                fill={negative ? balanceChartColor.lowest : balanceChartColor.axis}
                stroke="var(--color-surface)"
                strokeWidth={3}
                style={{
                  fontSize: "var(--fs-caption)",
                  fontWeight: negative ? 600 : 400,
                  paintOrder: "stroke",
                }}
              >
                {marker.label}
              </text>
            </g>
          );
        })}
        {selected != null && (
          <line
            x1={x(selected)}
            x2={x(selected)}
            y1={top}
            y2={bottom}
            stroke={balanceChartColor.axis}
            opacity={0.5}
          />
        )}
        {dates.map((date, index) => (
          <rect
            key={date}
            x={Math.max(
              left,
              x(index) -
                (width - left - right) / Math.max(dates.length - 1, 1) / 2,
            )}
            y={top}
            width={(width - left - right) / Math.max(dates.length - 1, 1)}
            height={bottom - top}
            fill="transparent"
            onPointerEnter={() => setSelectedDate(date)}
            onClick={() => {
              setSelectedDate(date);
              onSelect?.(index);
            }}
          />
        ))}
      </svg>
      <div className="ui-chart-controls">
        <label>
          {t("queryChartDate")}{" "}
          <select
            aria-label={t("queryChartDateLabel")}
            value={selected ?? ""}
            onChange={(event) =>
              setSelectedDate(
                event.target.value === ""
                  ? null
                  : (dates[Number(event.target.value)] ?? null),
              )
            }
          >
            <option value="">{t("select")}</option>
            {dates.map((date, index) => (
              <option key={date} value={index}>
                {formatDateOnly(date, language)}
              </option>
            ))}
          </select>
        </label>
        {onSelect && selected != null && (canSelect?.(selected) ?? true) && (
          <button type="button" onClick={() => onSelect(selected)}>
            {t("viewDayTransactions")}
          </button>
        )}
      </div>
      {selected != null && (
        <div className="ui-chart-tooltip" role="status">
          {tooltip(selected)}
        </div>
      )}
    </div>
  );
}

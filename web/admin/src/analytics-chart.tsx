import { useId, useMemo, useState } from "react";
import type { Point } from "./analytics-data";
import { formatValue, localDate } from "./analytics-data";

const chartColors = [
  "#0c614d",
  "#623a80",
  "#a14b26",
  "#256789",
  "#815805",
  "#944270",
];
const strokes = ["", "8 3", "2 4", "12 3 3 3", "5 3", "8 2 2 2"];
const width = 720;
const height = 226;
const left = 63;
const right = width - 18;
const top = 14;
const baseline = height - 23;

type ChartKind = "line" | "area" | "bar";

export function AnalyticsChart({
  points,
  title,
  from,
  to,
  bucket = 0,
  unit = "",
  kind = "line",
}: {
  points: Point[];
  title: string;
  from: string;
  to: string;
  bucket?: number;
  unit?: string;
  kind?: ChartKind;
}) {
  const titleID = useId();
  const [solo, setSolo] = useState<string>();
  const [stacked, setStacked] = useState(kind === "area");
  const [zoom, setZoom] = useState(100);
  const [cursor, setCursor] = useState<number>();
  const { names, times, series } = useMemo(() => {
    const times = [...new Set(points.map((point) => point.time))].sort();
    const series = new Map<string, Map<string, number>>();
    for (const point of points) {
      const key = point.series || title;
      if (!series.has(key)) series.set(key, new Map());
      series.get(key)?.set(point.time, point.value);
    }
    return { names: [...series.keys()].sort(), times, series };
  }, [points, title]);

  if (!times.length) return <p className="muted">No samples in this range.</p>;

  const allStart = Math.min(Date.parse(from), Date.parse(times[0]));
  const end = Math.max(Date.parse(to), Date.parse(times[times.length - 1]));
  const start = end - ((end - allStart) * zoom) / 100;
  const visible = times.filter((time) => Date.parse(time) >= start);
  const shown = names.includes(solo ?? "")
    ? names.filter((name) => name === solo)
    : names;
  const isStacked = stacked && shown.length > 1;
  let max = 1;
  for (const time of visible) {
    let total = 0;
    for (const name of shown) {
      const value = series.get(name)?.get(time);
      if (value === undefined) continue;
      total += value;
      max = Math.max(max, isStacked ? total : value);
    }
  }

  const x = (time: number) =>
    left + ((time - start) / Math.max(end - start, 1)) * (right - left);
  const y = (value: number) => baseline - (value / max) * (baseline - top);
  const selected = Math.min(cursor ?? visible.length - 1, visible.length - 1);
  const timestamp = visible[selected];
  const byTime = new Map<string, number>();

  return (
    <div className="analytics-chart">
      <div className="actions analytics-legend" aria-label="Chart series">
        {names.length > 1 &&
          names.map((name, index) => (
            <button
              type="button"
              className="series-toggle"
              key={name}
              aria-pressed={solo === name}
              onClick={() => setSolo(solo === name ? undefined : name)}
            >
              <span
                aria-hidden="true"
                style={{
                  backgroundColor: chartColors[index % chartColors.length],
                }}
              />
              {name}
            </button>
          ))}
        {kind === "area" && names.length > 1 && (
          <button
            type="button"
            aria-pressed={stacked}
            onClick={() => setStacked(!stacked)}
          >
            Stacked
          </button>
        )}
      </div>
      <svg
        className="analytics-plot"
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-labelledby={titleID}
        onPointerMove={(event) => {
          const box = event.currentTarget.getBoundingClientRect();
          const fraction =
            (((event.clientX - box.left) / box.width) * width - left) /
            (right - left);
          const time = start + fraction * (end - start);
          let nearest = 0;
          for (let index = 1; index < visible.length; index++)
            if (
              Math.abs(Date.parse(visible[index]) - time) <
              Math.abs(Date.parse(visible[nearest]) - time)
            )
              nearest = index;
          setCursor(nearest);
        }}
      >
        <title id={titleID}>{title}. Values by time bucket.</title>
        {[0, 0.25, 0.5, 0.75, 1].map((fraction) => (
          <g key={fraction}>
            <line
              x1={left}
              x2={right}
              y1={y(max * fraction)}
              y2={y(max * fraction)}
              className="analytics-gridline"
            />
            <text
              x={left - 8}
              y={y(max * fraction)}
              textAnchor="end"
              dominantBaseline="middle"
            >
              {formatValue(max * fraction, unit)}
            </text>
          </g>
        ))}
        {shown.map((name) => {
          const colorIndex = names.indexOf(name) % chartColors.length;
          const color = chartColors[colorIndex];
          const fragments: { time: string; floor: number; value: number }[][] =
            [[]];
          let previous: string | undefined;
          for (const time of visible) {
            const value = series.get(name)?.get(time);
            if (value === undefined) continue;
            if (
              previous &&
              bucket > 0 &&
              Date.parse(time) - Date.parse(previous) > bucket * 1000
            )
              fragments.push([]);
            const floor = byTime.get(time) ?? 0;
            fragments.at(-1)?.push({ time, floor, value });
            if (isStacked) byTime.set(time, floor + value);
            previous = time;
          }
          return (
            <g key={name} fill={color} stroke={color}>
              {fragments.map((segment) => {
                if (!segment.length) return null;
                const coordinates = segment.map(
                  ({ time, floor, value }) =>
                    `${x(Date.parse(time))},${y(floor + value)}`,
                );
                if (kind === "bar") {
                  const barWidth = Math.max(
                    2,
                    Math.min(
                      20,
                      (right - left) /
                        Math.max(10, visible.length * shown.length),
                    ),
                  );
                  const offset =
                    (shown.indexOf(name) - shown.length / 2) * barWidth;
                  return (
                    <g key={segment[0].time}>
                      {segment.map(({ time, value }) => (
                        <rect
                          key={time}
                          x={x(Date.parse(time)) + offset}
                          y={y(value)}
                          width={barWidth - 1}
                          height={baseline - y(value)}
                        />
                      ))}
                    </g>
                  );
                }
                return (
                  <g key={segment[0].time}>
                    {kind === "area" && (
                      <polygon
                        points={[
                          ...coordinates,
                          ...[...segment]
                            .reverse()
                            .map(
                              ({ time, floor }) =>
                                `${x(Date.parse(time))},${y(floor)}`,
                            ),
                        ].join(" ")}
                        opacity="0.16"
                        stroke="none"
                      />
                    )}
                    {segment.length === 1 ? (
                      <circle
                        cx={x(Date.parse(segment[0].time))}
                        cy={y(segment[0].floor + segment[0].value)}
                        r="3"
                      />
                    ) : (
                      <polyline
                        points={coordinates.join(" ")}
                        fill="none"
                        strokeWidth="2"
                        strokeDasharray={strokes[colorIndex]}
                        vectorEffect="non-scaling-stroke"
                      />
                    )}
                  </g>
                );
              })}
            </g>
          );
        })}
        {timestamp && (
          <line
            x1={x(Date.parse(timestamp))}
            x2={x(Date.parse(timestamp))}
            y1={top}
            y2={baseline}
            className="analytics-cursor"
          />
        )}
      </svg>
      <div className="analytics-axis muted">
        <span>{localDate(new Date(start).toISOString())}</span>
        <span>{localDate(new Date(end).toISOString())}</span>
      </div>
      <div className="analytics-chart-controls">
        <label>
          Zoom
          <input
            type="range"
            min="10"
            max="100"
            step="5"
            value={zoom}
            aria-valuetext={`Latest ${zoom}% of the range`}
            onChange={(event) => {
              setZoom(Number(event.target.value));
              setCursor(undefined);
            }}
          />
        </label>
        {visible.length > 1 && (
          <label>
            Inspect time bucket
            <input
              type="range"
              min="0"
              max={visible.length - 1}
              value={selected}
              aria-valuetext={localDate(timestamp)}
              onChange={(event) => setCursor(Number(event.target.value))}
            />
          </label>
        )}
      </div>
      {timestamp ? (
        <dl className="analytics-inspect">
          <dt>
            <time dateTime={timestamp}>{localDate(timestamp)}</time>
          </dt>
          {shown.map((name) => {
            const value = series.get(name)?.get(timestamp);
            return (
              <div key={name}>
                <dt>{name}</dt>
                <dd>
                  {value === undefined ? "No sample" : formatValue(value, unit)}
                </dd>
              </div>
            );
          })}
        </dl>
      ) : (
        <p className="muted">No samples in this part of the range.</p>
      )}
    </div>
  );
}

export function Sparkline({ values }: { values?: number[] }) {
  if (!values?.length) return <span className="muted">No samples</span>;
  const max = values.reduce((peak, value) => Math.max(peak, value), 1);
  const coordinates = values.map(
    (value, index) =>
      `${2 + (92 * index) / Math.max(values.length - 1, 1)},${24 - (22 * value) / max}`,
  );
  return (
    <svg
      className="analytics-sparkline"
      viewBox="0 0 96 26"
      role="img"
      aria-label={`First bucket ${formatValue(values[0])}, last bucket ${formatValue(values[values.length - 1])}, peak ${formatValue(max === 1 ? Math.max(...values) : max)}`}
    >
      {values.length === 1 ? (
        <circle
          cx="2"
          cy={24 - (22 * values[0]) / max}
          r="2"
          fill="currentColor"
        />
      ) : (
        <polyline
          points={coordinates.join(" ")}
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
        />
      )}
    </svg>
  );
}

import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { download, message, post, read, request, RequestError } from "./api";
import type { Session } from "./api";
import { Field, Heading, Notice } from "./common";
import {
  analyticsEndpoint,
  asLocalInput,
  eventLimit,
  eventReason,
  formatValue,
  leaderboards,
  localDate,
  localZone,
} from "./analytics-data";
import type {
  AnalyticsCapabilities,
  AnalyticsQuery,
  AnalyticsResult,
  AnalyticsView,
} from "./analytics-data";
import { trendGroups, trendMetrics } from "./analytics-catalog";
import { AnalyticsChart } from "./analytics-chart";
import { EntityResult, Rankings, ResultNotices } from "./analytics-results";
import type { OpenEntity } from "./analytics-results";

const headings: Record<AnalyticsView, string> = {
  trends: "Trends",
  leaderboard: "Leaderboards",
  user: "User explorer",
  channel: "Channel explorer",
  connection: "Connection drill-down",
  recorder: "Flight recorder",
};
const ranges = [
  ["900", "Last 15 minutes"],
  ["3600", "Last hour"],
  ["21600", "Last 6 hours"],
  ["86400", "Last 24 hours"],
  ["604800", "Last 7 days"],
  ["2592000", "Last 30 days"],
];
type DateRange = { from: string; to: string };
type Run = { view: AnalyticsView; query: AnalyticsQuery };
type Outcome = { data?: AnalyticsResult; error?: string };

function relativeRange(seconds: number): DateRange {
  const end = Math.floor(Date.now() / 1000) * 1000;
  return {
    from: asLocalInput(new Date(end - seconds * 1000)),
    to: asLocalInput(new Date(end)),
  };
}

function analyticsError(error: unknown) {
  if (error instanceof RequestError) {
    switch (error.status) {
      case 400:
        return "Check the selected time range and filters. The analytics request was rejected.";
      case 401:
        return "Your session has expired. Sign in again to view analytics.";
      case 403:
        return "Your role does not have permission for this analytics request.";
      case 404:
        return "This analytics view or its required export is disabled.";
      case 429:
        return "Analytics is busy. Try again shortly.";
      case 503:
        return "Stored analytics are temporarily unavailable. Try again when ClickHouse is reachable.";
    }
  }
  return message(error);
}

export function Analytics({ session }: { session: Session }) {
  const [capabilities, setCapabilities] = useState<AnalyticsCapabilities>();
  const [checking, setChecking] = useState(true);
  const [capabilityError, setCapabilityError] = useState("");
  const [reload, setReload] = useState(0);
  const [view, setView] = useState<AnalyticsView>("trends");
  const [preset, setPreset] = useState("3600");
  const [range, setRange] = useState(() => relativeRange(3600));
  const [metricKey, setMetric] = useState(trendMetrics[0].key);
  const [filters, setFilters] = useState<Record<string, string>>({});
  const [order, setOrder] = useState("total");
  const [entity, setEntity] = useState("");
  const [recorderTarget, setRecorderTarget] = useState<"user" | "client">(
    "user",
  );
  const [noise, setNoise] = useState("");
  const [run, setRun] = useState<Run>();
  const [outcomes, setOutcomes] = useState<Outcome[]>();
  const [validation, setValidation] = useState("");
  const [exporting, setExporting] = useState(false);
  const [action, setAction] = useState<{ text: string; error?: boolean }>();
  const exportRequest = useRef<AbortController>(undefined);
  const heading = useRef<HTMLHeadingElement>(null);

  const available = capabilities?.exports ?? [];
  const metric =
    trendMetrics.find((item) => item.key === metricKey) ?? trendMetrics[0];
  const missingSource =
    view === "trends" &&
    (!available.includes(metric.source) ||
      (metric.key === "delivered" && !available.includes("subscriptions")));
  const viewDisabled =
    (view === "user" ||
      view === "channel" ||
      view === "connection" ||
      view === "recorder") &&
    !available.includes("operations");

  useEffect(() => {
    const controller = new AbortController();
    read<AnalyticsCapabilities>(analyticsEndpoint + "capabilities", session, {
      signal: controller.signal,
    })
      .then((result) => {
        if (controller.signal.aborted) return;
        setCapabilities(result);
        const first = trendMetrics.find((item) =>
          (result.exports ?? []).includes(item.source),
        );
        if (first) setMetric(first.key);
      })
      .catch((error: unknown) => {
        if (!controller.signal.aborted)
          setCapabilityError(analyticsError(error));
      })
      .finally(() => {
        if (!controller.signal.aborted) setChecking(false);
      });
    return () => controller.abort();
  }, [session, reload]);

  useEffect(() => {
    if (!run) return;
    const controller = new AbortController();
    async function fetchResult(
      path: AnalyticsView,
      query: AnalyticsQuery,
    ): Promise<Outcome> {
      try {
        return {
          data: await read<AnalyticsResult>(analyticsEndpoint + path, session, {
            ...post(query),
            signal: controller.signal,
          }),
        };
      } catch (error) {
        return { error: analyticsError(error) };
      }
    }
    async function load(current: Run) {
      if (current.view !== "leaderboard") {
        const outcome = await fetchResult(current.view, current.query);
        if (!controller.signal.aborted) setOutcomes([outcome]);
        return;
      }
      const result: Outcome[] = [];
      for (const board of leaderboards) {
        const outcome = (capabilities?.exports ?? []).includes(board.source)
          ? await fetchResult(current.view, {
              ...current.query,
              metric: board.key,
            })
          : { error: `The ${board.source} export is disabled.` };
        if (controller.signal.aborted) return;
        result.push(outcome);
        setOutcomes([...result]);
      }
    }
    void load(run);
    return () => {
      controller.abort();
      exportRequest.current?.abort();
      exportRequest.current = undefined;
    };
  }, [run, session, capabilities]);

  function changeView(next: AnalyticsView) {
    setView(next);
    setRun(undefined);
    setOutcomes(undefined);
    setEntity("");
    setNoise("");
    setAction(undefined);
    setExporting(false);
    setValidation("");
  }

  const openEntity: OpenEntity = (
    next,
    target,
    previous,
    targetType = "client",
  ) => {
    changeView(next);
    setPreset("custom");
    setRange({
      from: asLocalInput(new Date(previous.from)),
      to: asLocalInput(new Date(previous.to)),
    });
    setEntity(target);
    if (next === "recorder") {
      setRecorderTarget(targetType);
      setNoise(previous.noise ?? "");
    }
    const key =
      next === "recorder"
        ? targetType
        : next === "connection"
          ? "client"
          : next;
    setRun({
      view: next,
      query: {
        from: previous.from,
        to: previous.to,
        limit: eventLimit,
        [key]: target,
        noise: next === "recorder" ? previous.noise : undefined,
      },
    });
    requestAnimationFrame(() => heading.current?.focus());
  };

  function filter(key: string, value: string) {
    setFilters((previous) => ({ ...previous, [key]: value }));
  }

  function runQuery(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setValidation("");
    const start = new Date(range.from);
    const end = new Date(range.to);
    if (!Number.isFinite(start.getTime()) || !(end > start)) {
      setValidation("Choose a To time after the From time.");
      return;
    }
    if (end.getTime() > Date.now() + 60_000 || start.getTime() < 0) {
      setValidation(
        "Choose a range between January 1970 and the current time.",
      );
      return;
    }
    if (end.getTime() - start.getTime() > 30 * 24 * 3600 * 1000) {
      setValidation("Choose a range of 30 days or less.");
      return;
    }

    const query: AnalyticsQuery = {
      from: start.toISOString(),
      to: end.toISOString(),
    };
    if (view === "trends") {
      query.metric = metric.key;
      for (const key of [
        "user",
        "client",
        "channel",
        "namespace",
        "op",
      ] as const) {
        const value = filters[key]?.trim();
        if (value) query[key] = value;
      }
      if (filters.code) query.code = Number(filters.code);
      if (metric.filters?.includes("label")) {
        const key = filters.label_key?.trim();
        const value = filters.label_value?.trim();
        const grouped = metric.key.endsWith("_by_label");
        if (
          (grouped && !key) ||
          (!key && value) ||
          (key && !value && !grouped)
        ) {
          setValidation(
            grouped
              ? "Enter the label key to group by."
              : "Enter both a label key and a label value.",
          );
          return;
        }
        if (key) query.label_key = key;
        if (value) query.label_value = value;
      }
    } else if (view === "leaderboard") {
      query.order = order;
    } else {
      const value = entity.trim();
      if (!value) {
        setValidation("Enter an identifier to search.");
        return;
      }
      const key =
        view === "connection"
          ? "client"
          : view === "recorder"
            ? recorderTarget
            : view;
      query[key] = value;
      query.limit = eventLimit;
      if (view === "recorder" && noise) query.noise = noise;
    }
    setAction(undefined);
    setExporting(false);
    setOutcomes(undefined);
    setRun({ view, query });
  }

  async function exportCSV() {
    if (
      !run ||
      run.view !== "recorder" ||
      exportRequest.current ||
      session.role !== "admin"
    )
      return;
    const controller = new AbortController();
    exportRequest.current = controller;
    setAction(undefined);
    setExporting(true);
    try {
      const body = { ...run.query, limit: undefined };
      const response = await request(analyticsEndpoint + "export", session, {
        ...post(body),
        signal: controller.signal,
      });
      const blob = await response.blob();
      if (controller.signal.aborted) return;
      download(blob, "analytics-flight-recorder.csv");
      const partial = response.headers.get("X-Analytics-Partial") === "true";
      const truncated =
        response.headers.get("X-Analytics-Truncated") === "true";
      setAction({
        text: [
          "CSV downloaded with UTC timestamps.",
          partial && "Some analytics data was unavailable.",
          truncated && "The export limit was reached.",
        ]
          .filter(Boolean)
          .join(" "),
      });
    } catch (error) {
      if (!controller.signal.aborted)
        setAction({ text: analyticsError(error), error: true });
    } finally {
      if (exportRequest.current === controller) {
        exportRequest.current = undefined;
        setExporting(false);
      }
    }
  }

  async function copyTimeline() {
    const events = outcomes?.[0]?.data?.events?.slice(0, eventLimit) ?? [];
    const lines = events.map((event) =>
      [
        localDate(event.time),
        event.op,
        event.client,
        event.user,
        event.channel,
        eventReason(event),
        event.duration === undefined ? "" : formatValue(event.duration, "ms"),
      ]
        .map((value) => value ?? "")
        .join("\t"),
    );
    try {
      await navigator.clipboard.writeText(lines.join("\n"));
      setAction({ text: "Visible events copied." });
    } catch {
      setAction({ text: "The browser blocked clipboard access.", error: true });
    }
  }

  const query = run?.query;
  const data = outcomes?.[0]?.data;
  const chartMetric = trendMetrics.find((item) => item.key === query?.metric);
  const triggerLabel =
    view === "trends"
      ? "Load trend"
      : view === "leaderboard"
        ? "Load rankings"
        : "Search";
  const tabs: AnalyticsView[] = ["trends", "leaderboard", "user", "channel"];
  if (capabilities?.flight_recorder) tabs.push("recorder");
  if (view === "connection") tabs.push("connection");

  return (
    <>
      <Heading title="Analytics" />
      {checking && <Notice>Checking analytics availability…</Notice>}
      {capabilityError && (
        <div className="panel">
          <Notice error>{capabilityError}</Notice>
          <button
            type="button"
            onClick={() => {
              setCapabilityError("");
              setChecking(true);
              setReload((count) => count + 1);
            }}
          >
            Retry availability check
          </button>
        </div>
      )}
      {capabilities && (
        <>
          <nav className="analytics-nav" aria-label="Analytics views">
            {tabs.map((tab) => (
              <button
                key={tab}
                type="button"
                aria-pressed={tab === view}
                onClick={() => {
                  if (view !== tab) changeView(tab);
                }}
              >
                {headings[tab]}
              </button>
            ))}
          </nav>
          <section className="panel" aria-labelledby="analytics-view-heading">
            <div className="section-heading">
              <h2 id="analytics-view-heading" ref={heading} tabIndex={-1}>
                {headings[view]}
              </h2>
              {view === "recorder" && (
                <span className="badge">Experimental</span>
              )}
            </div>
            <form className="analytics-form" onSubmit={runQuery}>
              <div className="controls">
                <Field title="Time range">
                  <select
                    value={preset}
                    onChange={(event) => {
                      const value = event.target.value;
                      setPreset(value);
                      if (value !== "custom")
                        setRange(relativeRange(Number(value)));
                    }}
                  >
                    {ranges.map(([key, title]) => (
                      <option key={key} value={key}>
                        {title}
                      </option>
                    ))}
                    <option value="custom">Custom range</option>
                  </select>
                </Field>
                {(["from", "to"] as const).map((edge) => (
                  <Field
                    key={edge}
                    title={`${edge === "from" ? "From" : "To"} (${localZone})`}
                  >
                    <input
                      type="datetime-local"
                      step="1"
                      value={range[edge]}
                      required
                      onChange={(event) => {
                        setPreset("custom");
                        const value = event.target.value;
                        setRange((current) => ({ ...current, [edge]: value }));
                      }}
                    />
                  </Field>
                ))}
              </div>
              <div className="controls">
                {view === "trends" && (
                  <>
                    <Field title="Metric">
                      <select
                        value={metricKey}
                        onChange={(event) => {
                          setMetric(event.target.value);
                          setFilters({});
                        }}
                      >
                        {trendGroups.map((group) => (
                          <optgroup key={group.title} label={group.title}>
                            {group.metrics.map((item) => (
                              <option key={item.key} value={item.key}>
                                {item.title}
                              </option>
                            ))}
                          </optgroup>
                        ))}
                      </select>
                    </Field>
                    {(
                      [
                        "user",
                        "client",
                        "channel",
                        "namespace",
                        "op",
                        "code",
                      ] as const
                    )
                      .filter((key) => metric.filters?.includes(key))
                      .map((key) => (
                        <Field
                          key={key}
                          title={
                            {
                              user: "User ID",
                              client: "Client ID",
                              channel: "Channel",
                              namespace: "Namespace",
                              op: "Operation",
                              code: "Reason code",
                            }[key]
                          }
                        >
                          <input
                            value={filters[key] ?? ""}
                            autoComplete="off"
                            spellCheck={false}
                            type={key === "code" ? "number" : "text"}
                            min={key === "code" ? 1 : undefined}
                            max={key === "code" ? 4294967295 : undefined}
                            onChange={(event) =>
                              filter(key, event.target.value)
                            }
                          />
                        </Field>
                      ))}
                    {metric.filters?.includes("label") && (
                      <>
                        <Field title="Label key">
                          <input
                            value={filters.label_key ?? ""}
                            onChange={(event) =>
                              filter("label_key", event.target.value)
                            }
                            autoComplete="off"
                            spellCheck={false}
                          />
                        </Field>
                        <Field title="Label value">
                          <input
                            value={filters.label_value ?? ""}
                            onChange={(event) =>
                              filter("label_value", event.target.value)
                            }
                            autoComplete="off"
                            spellCheck={false}
                          />
                        </Field>
                      </>
                    )}
                  </>
                )}
                {view === "leaderboard" && (
                  <Field title="Order by">
                    <select
                      value={order}
                      onChange={(event) => setOrder(event.target.value)}
                    >
                      <option value="total">Total over the range</option>
                      <option value="peak">Busiest time bucket</option>
                    </select>
                  </Field>
                )}
                {view === "recorder" && (
                  <Field title="Search by">
                    <select
                      value={recorderTarget}
                      onChange={(event) => {
                        setRecorderTarget(
                          event.target.value === "client" ? "client" : "user",
                        );
                        setEntity("");
                      }}
                    >
                      <option value="user">User ID</option>
                      <option value="client">Client ID</option>
                    </select>
                  </Field>
                )}
                {view !== "trends" && view !== "leaderboard" && (
                  <Field
                    title={
                      view === "channel"
                        ? "Channel"
                        : view === "connection" ||
                            (view === "recorder" && recorderTarget === "client")
                          ? "Client ID"
                          : "User ID"
                    }
                  >
                    <input
                      value={entity}
                      onChange={(event) => setEntity(event.target.value)}
                      required
                      autoComplete="off"
                      spellCheck={false}
                    />
                  </Field>
                )}
                {view === "recorder" && (
                  <Field title="Noise filter">
                    <select
                      value={noise}
                      onChange={(event) => setNoise(event.target.value)}
                    >
                      <option value="">All events</option>
                      <option value="important">Hide routine operations</option>
                      <option value="errors">Errors and disconnects</option>
                      <option value="lifecycle">Connect and disconnect</option>
                    </select>
                  </Field>
                )}
                <button
                  type="submit"
                  className="primary"
                  disabled={missingSource || viewDisabled}
                >
                  {triggerLabel}
                </button>
              </div>
            </form>
            {missingSource && (
              <Notice>
                {metric.key === "delivered"
                  ? "Delivered messages require the publications and subscriptions exports."
                  : `This metric requires the ${metric.source} export.`}
              </Notice>
            )}
            {viewDisabled && (
              <Notice>This view requires the operations export.</Notice>
            )}
            {validation && <Notice error>{validation}</Notice>}
          </section>
          {run && !outcomes && <Notice>Loading stored analytics…</Notice>}
          {query && outcomes && (
            <p className="analytics-result-range muted">
              <time dateTime={query.from}>{localDate(query.from)}</time> to{" "}
              <time dateTime={query.to}>{localDate(query.to)}</time>
            </p>
          )}
          {query && outcomes && view === "leaderboard" && (
            <div className="columns analytics-two-columns">
              {leaderboards.map((board, index) => {
                const result = outcomes[index];
                return result?.data ? (
                  <div key={board.key} className="analytics-stack">
                    <ResultNotices result={result.data} />
                    <Rankings
                      title={board.title}
                      rows={result.data.ranks ?? []}
                      open={(name) => openEntity(board.target, name, query)}
                    />
                  </div>
                ) : (
                  <section key={board.key} className="panel">
                    <h2>{board.title}</h2>
                    {result?.error ? (
                      <Notice error>{result.error}</Notice>
                    ) : (
                      <Notice>Loading rankings…</Notice>
                    )}
                  </section>
                );
              })}
            </div>
          )}
          {view !== "leaderboard" && outcomes?.[0]?.error && (
            <Notice error>{outcomes[0].error}</Notice>
          )}
          {query && data && view === "trends" && chartMetric && (
            <section className="panel">
              <div className="section-heading">
                <h2>{chartMetric.title}</h2>
                {data.bucket_seconds && (
                  <span className="muted">
                    {data.bucket_seconds.toLocaleString()} s buckets
                  </span>
                )}
              </div>
              <ResultNotices result={data} />
              {chartMetric.key === "delivered" && (
                <p className="muted">
                  Estimate based on publications and sampled subscriber counts.
                </p>
              )}
              <AnalyticsChart
                key={JSON.stringify(query)}
                title={chartMetric.title}
                from={query.from}
                to={query.to}
                points={(data.points ?? []).map((point) => ({
                  ...point,
                  value:
                    chartMetric.unit?.endsWith("/s") && data.bucket_seconds
                      ? point.value / data.bucket_seconds
                      : point.value,
                }))}
                bucket={data.bucket_seconds}
                unit={chartMetric.unit}
                kind={chartMetric.kind}
              />
            </section>
          )}
          {query && data && view !== "trends" && view !== "leaderboard" && (
            <>
              <div className="section-heading analytics-result-heading">
                <h2 className="mono">
                  {query.user ?? query.channel ?? query.client}
                </h2>
                {capabilities.flight_recorder &&
                  (view === "connection" || view === "user") && (
                    <button
                      type="button"
                      onClick={() => {
                        const value = query.client ?? query.user;
                        if (value)
                          openEntity(
                            "recorder",
                            value,
                            query,
                            view === "user" ? "user" : "client",
                          );
                      }}
                    >
                      Open in flight recorder
                    </button>
                  )}
                {view === "recorder" && (
                  <div className="actions">
                    <button
                      type="button"
                      disabled={!data.events?.length}
                      onClick={copyTimeline}
                    >
                      Copy visible events
                    </button>
                    {session.role === "admin" && (
                      <button
                        type="button"
                        disabled={exporting}
                        onClick={exportCSV}
                      >
                        {exporting ? "Exporting…" : "Download CSV (UTC)"}
                      </button>
                    )}
                  </div>
                )}
              </div>
              {action && <Notice error={action.error}>{action.text}</Notice>}
              <ResultNotices result={data} />
              <EntityResult
                view={view}
                result={data}
                query={query}
                open={openEntity}
              />
            </>
          )}
        </>
      )}
    </>
  );
}

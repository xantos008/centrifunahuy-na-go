import { useId, useRef } from "react";
import type { ReactNode } from "react";
import {
  eventLimit,
  eventReason,
  formatValue,
  humanize,
  localDate,
} from "./analytics-data";
import type {
  AnalyticsEvent,
  AnalyticsQuery,
  AnalyticsResult,
  Profile,
  Rank,
} from "./analytics-data";
import { AnalyticsChart, Sparkline } from "./analytics-chart";
import { Metric, Notice } from "./common";

export type Entity = "user" | "channel" | "connection" | "recorder";
export type OpenEntity = (
  entity: Entity,
  value: string,
  query: AnalyticsQuery,
  recorderTarget?: "user" | "client",
) => void;

function ResultTable({
  title,
  headings,
  children,
}: {
  title: string;
  headings: string[];
  children: ReactNode;
}) {
  return (
    <div
      className="table-scroll analytics-table"
      tabIndex={0}
      role="region"
      aria-label={title}
    >
      <table aria-label={title}>
        <thead>
          <tr>
            {headings.map((label) => (
              <th scope="col" key={label}>
                {label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

function EntityButton({
  value,
  onClick,
}: {
  value?: string;
  onClick: (value: string) => void;
}) {
  return value ? (
    <button
      type="button"
      className="analytics-entity mono"
      onClick={() => onClick(value)}
    >
      {value}
    </button>
  ) : (
    "—"
  );
}

export function Rankings({
  title,
  rows,
  open,
}: {
  title: string;
  rows: Rank[];
  open: (name: string) => void;
}) {
  return (
    <section className="panel analytics-ranking">
      <h2>{title}</h2>
      {rows.length ? (
        <ResultTable
          title={title}
          headings={["Name", "Total", "Peak", "By time bucket"]}
        >
          {rows.slice(0, 10).map((rank) => (
            <tr key={rank.name}>
              <th scope="row">
                <EntityButton value={rank.name} onClick={open} />
              </th>
              <td>{formatValue(rank.total)}</td>
              <td>{formatValue(rank.peak)}</td>
              <td>
                <Sparkline values={rank.points} />
              </td>
            </tr>
          ))}
        </ResultTable>
      ) : (
        <p className="muted">No ranked entities in this range.</p>
      )}
    </section>
  );
}

export function ResultNotices({ result }: { result: AnalyticsResult }) {
  return (
    <>
      {result.partial && (
        <Notice>
          Partial results. Some analytics data was unavailable for this request.
        </Notice>
      )}
      {result.truncated && (
        <Notice>
          Result limit reached. Narrow the time range or refine the filters to
          see more detail.
        </Notice>
      )}
    </>
  );
}

function EventRows({
  title,
  events,
  query,
  open,
  firstRows,
}: {
  title: string;
  events: AnalyticsEvent[];
  query: AnalyticsQuery;
  open: OpenEntity;
  firstRows: Map<string, number>;
}) {
  const prefix = useId();
  return (
    <ResultTable
      title={title}
      headings={[
        "Local time",
        "Operation",
        "Client",
        "User",
        "Channel",
        "Node",
        "Reason",
        "Duration",
      ]}
    >
      {events.map((event, index) => (
        <tr
          key={index}
          data-first-client-row={
            event.client && firstRows.get(event.client) === index
              ? event.client
              : undefined
          }
          tabIndex={-1}
          id={`${prefix}-${index}`}
        >
          <td>
            <time dateTime={event.time}>{localDate(event.time)}</time>
          </td>
          <td>
            {event.op}
            {event.method && (
              <span className="muted analytics-event-detail">
                {event.method}
              </span>
            )}
          </td>
          <td>
            <EntityButton
              value={event.client}
              onClick={(value) => open("connection", value, query)}
            />
          </td>
          <td>
            <EntityButton
              value={event.user}
              onClick={(value) => open("user", value, query)}
            />
          </td>
          <td>
            <EntityButton
              value={event.channel}
              onClick={(value) => open("channel", value, query)}
            />
          </td>
          <td>{event.node || "—"}</td>
          <td>{eventReason(event) || "—"}</td>
          <td>
            {event.duration === undefined
              ? "—"
              : formatValue(event.duration, "ms")}
          </td>
        </tr>
      ))}
    </ResultTable>
  );
}

function Timeline({
  events,
  profiles,
  query,
  jump,
}: {
  events: AnalyticsEvent[];
  profiles: Profile[];
  query: AnalyticsQuery;
  jump: (client: string) => void;
}) {
  const from = Date.parse(query.from);
  const to = Date.parse(query.to);
  const position = (time: number) =>
    Math.min(100, Math.max(0, ((time - from) / (to - from)) * 100));
  const connections = new Map<
    string,
    { first: number; last: number; events: AnalyticsEvent[] }
  >();
  for (const event of events) {
    if (!event.client) continue;
    const time = Date.parse(event.time);
    const lane = connections.get(event.client) ?? {
      first: time,
      last: time,
      events: [],
    };
    lane.events.push(event);
    lane.first = Math.min(lane.first, time);
    lane.last = Math.max(lane.last, time);
    connections.set(event.client, lane);
  }
  for (const profile of profiles) {
    const lane = connections.get(profile.client);
    if (lane && profile.connected_at && Date.parse(profile.connected_at) > 0)
      lane.first = Math.min(lane.first, Date.parse(profile.connected_at));
  }
  if (!connections.size) return null;
  return (
    <section className="panel">
      <h2>Connection timeline</h2>
      <div className="analytics-axis muted">
        <span>{localDate(query.from)}</span>
        <span>{localDate(query.to)}</span>
      </div>
      <div className="analytics-lanes">
        {[...connections].map(([client, { first, last, events }]) => (
          <button
            className="analytics-lane"
            key={client}
            type="button"
            onClick={() => jump(client)}
            aria-label={`Jump to connection ${client}. ${events.length} events, ${events.filter((event) => event.error).length} errors.`}
          >
            <span className="mono">{client}</span>
            <span className="analytics-lane-track" aria-hidden="true">
              <span
                className="analytics-lane-span"
                style={{
                  left: `${position(first)}%`,
                  width: `${position(last) - position(first)}%`,
                }}
              />
              {events.map((event, index) => (
                <span
                  key={index}
                  className={
                    event.error ||
                    (event.disconnect && event.disconnect !== 3000)
                      ? "analytics-tick issue"
                      : "analytics-tick"
                  }
                  style={{ left: `${position(Date.parse(event.time))}%` }}
                />
              ))}
            </span>
          </button>
        ))}
      </div>
      <p className="muted">
        Tall ticks mark errors and abnormal disconnects. Select a connection to
        jump to its first visible event.
      </p>
    </section>
  );
}

function Profiles({
  profiles,
  query,
  open,
}: {
  profiles: Profile[];
  query: AnalyticsQuery;
  open: OpenEntity;
}) {
  return (
    <section className="panel">
      <h2>Connection profiles</h2>
      {profiles.length ? (
        <ResultTable
          title="Connection profiles"
          headings={[
            "Client",
            "User",
            "SDK",
            "Transport",
            "Node",
            "Connected at",
            "Ping RTT p95",
            "Labels",
          ]}
        >
          {profiles.map((profile) => (
            <tr key={profile.client}>
              <th scope="row">
                <EntityButton
                  value={profile.client}
                  onClick={(value) => open("connection", value, query)}
                />
              </th>
              <td>
                <EntityButton
                  value={profile.user}
                  onClick={(value) => open("user", value, query)}
                />
              </td>
              <td>
                {[profile.name, profile.version].filter(Boolean).join(" ") ||
                  "—"}
              </td>
              <td>{profile.transport || "—"}</td>
              <td>{profile.node || "—"}</td>
              <td>
                {profile.connected_at &&
                Date.parse(profile.connected_at) > 0 ? (
                  <time dateTime={profile.connected_at}>
                    {localDate(profile.connected_at)}
                  </time>
                ) : (
                  "—"
                )}
                {profile.tail && (
                  <span className="muted analytics-event-detail">
                    Connected before this range
                  </span>
                )}
              </td>
              <td>
                {profile.latency_p95
                  ? formatValue(profile.latency_p95, "ms")
                  : "—"}
              </td>
              <td>
                {Object.entries(profile.labels ?? {})
                  .map(([key, value]) => `${key}=${value}`)
                  .join(", ") || "—"}
              </td>
            </tr>
          ))}
        </ResultTable>
      ) : (
        <p className="muted">No connection profiles were found.</p>
      )}
    </section>
  );
}

const summaryTitles: Record<string, string> = {
  latency_p95: "Connection latency p95",
  delivered: "Delivered messages",
  delivered_per_second: "Delivered per second",
  delivered_per_minute: "Delivered per minute",
  peak_delivered_bucket: "Peak delivered per bucket",
  peak_delivered_per_second: "Peak bucket rate per second",
  peak_delivered_per_minute: "Peak bucket rate per minute",
};

export function EntityResult({
  view,
  result,
  query,
  open,
}: {
  view: Entity;
  result: AnalyticsResult;
  query: AnalyticsQuery;
  open: OpenEntity;
}) {
  const eventsSection = useRef<HTMLElement>(null);
  const timeline = view === "recorder";
  const events = (result.events ?? []).slice(0, eventLimit);
  const profiles = result.profiles ?? [];
  const firstRows = new Map<string, number>();
  for (const [index, event] of events.entries()) {
    if (event.client && !firstRows.has(event.client))
      firstRows.set(event.client, index);
  }
  const jump = (client: string) => {
    const row = eventsSection.current?.querySelector<HTMLElement>(
      `tr[data-first-client-row="${CSS.escape(client)}"]`,
    );
    row?.focus();
    row?.scrollIntoView({ block: "nearest", inline: "nearest" });
  };
  const summary = { ...result.summary };
  if (view === "channel" && summary.delivered !== undefined) {
    const seconds = (Date.parse(query.to) - Date.parse(query.from)) / 1000;
    summary.delivered_per_second = summary.delivered / seconds;
    summary.delivered_per_minute = summary.delivered_per_second * 60;
    if (result.bucket_seconds && summary.peak_delivered_bucket !== undefined) {
      summary.peak_delivered_per_second =
        summary.peak_delivered_bucket / result.bucket_seconds;
      summary.peak_delivered_per_minute =
        summary.peak_delivered_per_second * 60;
    }
  }
  const labels = Object.entries(summary);
  const openRelated: OpenEntity = (entity, value, range) =>
    open(
      view === "recorder" && entity === "connection" ? "recorder" : entity,
      value,
      range,
    );
  const points = result.points ?? [];
  const series = [...new Set(points.map((point) => point.series))];

  return (
    <>
      {result.namespace && (
        <p>
          Namespace <strong className="mono">{result.namespace}</strong>
        </p>
      )}
      {labels.length > 0 && (
        <dl className="metrics" aria-label="Headline metrics">
          {labels.map(([key, value]) => (
            <Metric key={key} title={summaryTitles[key] ?? humanize(key)}>
              {formatValue(value, key.includes("latency") ? "ms" : "")}
            </Metric>
          ))}
        </dl>
      )}
      {series.length > 0 && (
        <div className="columns">
          {series.map((key) => (
            <section key={key} className="panel">
              <h2>{humanize(key)}</h2>
              <AnalyticsChart
                points={points.filter((point) => point.series === key)}
                title={humanize(key)}
                from={query.from}
                to={query.to}
                bucket={result.bucket_seconds}
                unit={key.includes("latency") ? "ms" : ""}
              />
            </section>
          ))}
        </div>
      )}
      {view === "channel" && (
        <div className="columns">
          {["publishers", "subscribers"].map((group) => (
            <Rankings
              key={group}
              title={`Top ${group}`}
              rows={(result.ranks ?? []).filter((row) => row.group === group)}
              open={(name) => open("user", name, query)}
            />
          ))}
        </div>
      )}
      {(timeline || view === "connection" || profiles.length > 0) && (
        <Profiles profiles={profiles} query={query} open={openRelated} />
      )}
      {timeline && (
        <Timeline
          events={events}
          profiles={profiles}
          query={query}
          jump={jump}
        />
      )}
      <section className="panel" ref={eventsSection}>
        <div className="section-heading">
          <h2>
            {timeline
              ? "Operation timeline"
              : view === "channel"
                ? "Channel errors and disconnects"
                : "Key events"}
          </h2>
          {events.length > 0 && (
            <span className="muted">
              {events.length} {events.length === 1 ? "event" : "events"}
            </span>
          )}
        </div>
        {events.length ? (
          <EventRows
            title="Analytics events"
            events={events}
            query={query}
            open={openRelated}
            firstRows={firstRows}
          />
        ) : (
          <p className="muted">
            No matching events are available in this range.
          </p>
        )}
      </section>
    </>
  );
}

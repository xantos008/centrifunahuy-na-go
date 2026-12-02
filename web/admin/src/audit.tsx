import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { download, message, request, RequestError } from "./api";
import type { Session } from "./api";
import { Field, Heading, JSONView, Notice } from "./common";

type AuditEvent = {
  id: string;
  time: string;
  actor: string;
  role: string;
  action: string;
  result: string;
};

type Query = {
  actor: string;
  action: string;
  after?: string;
  through?: string;
};

type AuditPage = {
  events: AuditEvent[];
  through: string;
  next_after?: string;
};

type Result =
  | { kind: "loading" }
  | { kind: "page"; page: AuditPage; raw: string }
  | { kind: "unavailable" }
  | { kind: "error"; message: string };

const emptyQuery: Query = { actor: "", action: "" };

function exportPath(query: Query) {
  const params = new URLSearchParams({ limit: "50" });
  if (query.actor !== "") params.set("actor", query.actor);
  if (query.action !== "") params.set("action", query.action);
  if (query.after !== undefined) params.set("after", query.after);
  if (query.through !== undefined) params.set("through", query.through);
  return `admin/x/v1/audit/export?${params}`;
}

function decodePage(raw: string): AuditPage {
  // The server emits PostgreSQL bigint IDs as JSON integers. Keep exact cursor
  // digits and retain the original response bytes for download.
  return JSON.parse(
    raw,
    (key, value: unknown, context?: { source?: string }) => {
      if (key !== "id" && key !== "through" && key !== "next_after") {
        return value;
      }
      const integer =
        context?.source ??
        (typeof value === "number" && Number.isSafeInteger(value)
          ? String(value)
          : "");
      if (!/^\d+$/.test(integer)) {
        throw new Error("This browser could not read the audit page cursor.");
      }
      return integer;
    },
  );
}

function AuditEvents({ events }: { events: AuditEvent[] }) {
  return (
    <div
      className="table-scroll"
      role="region"
      aria-label="Audit events"
      tabIndex={0}
    >
      <table>
        <thead>
          <tr>
            <th scope="col">Time</th>
            <th scope="col">Actor</th>
            <th scope="col">Role</th>
            <th scope="col">Action</th>
            <th scope="col">Result</th>
            <th scope="col">Details</th>
          </tr>
        </thead>
        <tbody>
          {events.map((event) => (
            <tr key={event.id}>
              <td>
                <time dateTime={event.time}>
                  {new Date(event.time).toLocaleString()}
                </time>
              </td>
              <td className="mono" translate="no">
                {event.actor}
              </td>
              <td>{event.role}</td>
              <td className="mono" translate="no">
                {event.action}
              </td>
              <td>
                <span className="badge">{event.result}</span>
              </td>
              <td>
                <details>
                  <summary>Event details</summary>
                  <JSONView data={event} />
                </details>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function Audit({ session }: { session: Session }) {
  const [query, setQuery] = useState<Query>(emptyQuery);
  const [result, setResult] = useState<Result>({ kind: "loading" });
  const eventsHeading = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    if (session.role !== "admin") return;
    const controller = new AbortController();
    async function load() {
      try {
        const response = await request(exportPath(query), session, {
          signal: controller.signal,
        });
        const raw = await response.text();
        if (!controller.signal.aborted) {
          setResult({ kind: "page", page: decodePage(raw), raw });
        }
      } catch (error) {
        if (controller.signal.aborted) return;
        if (error instanceof RequestError && error.status === 404) {
          setResult({ kind: "unavailable" });
        } else {
          setResult({ kind: "error", message: message(error) });
        }
      }
    }
    void load();
    return () => controller.abort();
  }, [query, session]);

  function navigate(next: Query) {
    eventsHeading.current?.focus();
    setResult({ kind: "loading" });
    setQuery(next);
  }

  function filter(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const fields = new FormData(event.currentTarget);
    navigate({
      actor: String(fields.get("actor") ?? ""),
      action: String(fields.get("action") ?? ""),
    });
  }

  if (session.role !== "admin") {
    return <Notice error>Audit log access requires the admin role.</Notice>;
  }

  const loading = result.kind === "loading";
  const page = result.kind === "page" ? result.page : undefined;
  const through = query.through ?? page?.through;
  return (
    <>
      <Heading title="Audit log" />
      <form className="panel controls" onSubmit={filter}>
        <Field title="Actor (exact)">
          <input
            name="actor"
            autoComplete="off"
            spellCheck={false}
            maxLength={1024}
          />
        </Field>
        <Field title="Action (exact)">
          <input
            name="action"
            autoComplete="off"
            spellCheck={false}
            maxLength={128}
          />
        </Field>
        <button className="primary" disabled={loading}>
          Apply filters
        </button>
      </form>
      <section className="panel" aria-labelledby="audit-events-title">
        <div className="section-heading">
          <h2 id="audit-events-title" ref={eventsHeading} tabIndex={-1}>
            Audit events
          </h2>
          {result.kind === "page" && result.page.events.length > 0 && (
            <button
              onClick={() =>
                download(
                  new Blob([result.raw], { type: "application/json" }),
                  "cedrazeka-audit-page.json",
                )
              }
            >
              Download page as JSON
            </button>
          )}
        </div>
        {loading && <Notice>Loading audit events…</Notice>}
        {result.kind === "unavailable" && (
          <Notice>
            Durable audit storage is unavailable on this instance.
          </Notice>
        )}
        {result.kind === "error" && (
          <>
            <Notice error>{result.message}</Notice>
            <div className="actions">
              <button onClick={() => navigate({ ...query })}>Retry</button>
            </div>
          </>
        )}
        {page && (
          <>
            {page.events.length > 0 ? (
              <>
                <p className="muted" role="status">
                  {page.events.length.toLocaleString()}{" "}
                  {page.events.length === 1 ? "event" : "events"}
                </p>
                <AuditEvents events={page.events} />
              </>
            ) : (
              <Notice>No audit events match this page and its filters.</Notice>
            )}
            <div className="actions">
              {query.after && (
                <button
                  onClick={() =>
                    navigate({
                      ...query,
                      after: undefined,
                      through,
                    })
                  }
                >
                  First page
                </button>
              )}
              {page.next_after && (
                <button
                  onClick={() =>
                    navigate({
                      ...query,
                      after: page.next_after,
                      through,
                    })
                  }
                >
                  Next page
                </button>
              )}
              <button
                onClick={() =>
                  navigate({ actor: query.actor, action: query.action })
                }
              >
                Refresh audit range
              </button>
            </div>
          </>
        )}
      </section>
    </>
  );
}

import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { download, message, post, request } from "./api";
import type { Session, Target } from "./api";
import { Field, Heading, Notice } from "./common";
import { TargetFields } from "./inspect";

const maxEvents = 2_000;
const maxCharacters = 2 * 1024 * 1024;

export function Trace({
  session,
  initialTarget,
}: {
  session: Session;
  initialTarget?: Target;
}) {
  const [target, setTarget] = useState<Target>(
    initialTarget ?? { type: "user", entity: "" },
  );
  const [filter, setFilter] = useState("");
  const [events, setEvents] = useState<string[]>([]);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");
  const [active, setActive] = useState(false);
  const controller = useRef<AbortController>(undefined);
  useEffect(() => {
    const stop = () => controller.current?.abort();
    window.addEventListener("pagehide", stop);
    return () => {
      stop();
      window.removeEventListener("pagehide", stop);
    };
  }, []);

  async function start(event: FormEvent) {
    event.preventDefault();
    if (controller.current) return;
    const run = new AbortController();
    controller.current = run;
    setActive(true);
    setError("");
    setEvents([]);
    setStatus("Connecting…");
    const buffer: string[] = [];
    let pending = "";
    let characters = 0;
    let limited = false;

    function append(text: string) {
      if (!text.trim()) return;
      if (
        buffer.length === maxEvents ||
        characters + text.length > maxCharacters
      ) {
        limited = true;
        run.abort();
        return;
      }
      JSON.parse(text);
      buffer.push(text);
      characters += text.length;
    }

    try {
      const response = await request("admin/trace", session, {
        ...post({ ...target, filter: filter || undefined }),
        signal: run.signal,
      });
      if (!response.body) throw new Error("The trace stream has no body.");
      setStatus("Streaming");
      const lines = response.body
        .pipeThrough(new TextDecoderStream())
        .getReader();
      try {
        for (;;) {
          const chunk = await lines.read();
          if (chunk.done) {
            append(pending);
            break;
          }
          const complete = (pending + chunk.value).split("\n");
          pending = complete.pop() ?? "";
          for (const line of complete) {
            append(line);
            if (limited) break;
          }
          setEvents([...buffer]);
          if (limited || pending.length > maxCharacters) {
            limited = true;
            run.abort();
            break;
          }
        }
        setStatus(limited ? "Capture limit reached." : "Stream ended.");
      } finally {
        if (!run.signal.aborted) run.abort();
        lines.releaseLock();
      }
    } catch (error) {
      if (
        run.signal.aborted &&
        run.signal.reason instanceof DOMException &&
        run.signal.reason.name === "AbortError" &&
        error instanceof DOMException &&
        error.name === "AbortError"
      ) {
        setStatus(limited ? "Capture limit reached." : "Trace stopped.");
      } else {
        setStatus("");
        setError(
          error instanceof SyntaxError
            ? "The stream returned an invalid NDJSON event."
            : message(error),
        );
      }
    } finally {
      setEvents([...buffer]);
      setActive(false);
      controller.current = undefined;
    }
  }

  return (
    <>
      <Heading title="Live trace">
        <button
          disabled={events.length === 0}
          onClick={() =>
            download(
              new Blob([events.join("\n"), "\n"], {
                type: "application/x-ndjson",
              }),
              "cedrazeka-trace.ndjson",
            )
          }
        >
          Download NDJSON
        </button>
      </Heading>
      <form className="panel controls" onSubmit={start}>
        <TargetFields value={target} onChange={setTarget} disabled={active} />
        <Field title="CEL filter (optional)">
          <input
            name="filter"
            autoComplete="off"
            spellCheck={false}
            value={filter}
            disabled={active}
            onChange={(event) => setFilter(event.target.value)}
          />
        </Field>
        {active ? (
          <button
            type="button"
            onClick={(event) => {
              event.preventDefault();
              controller.current?.abort();
            }}
          >
            Stop trace
          </button>
        ) : (
          <button className="primary">Start trace</button>
        )}
      </form>
      {error && <Notice error>{error}</Notice>}
      <section className="panel">
        <div className="section-heading">
          <h2>Redacted events</h2>
          <span className="badge">
            {events.length.toLocaleString()}{" "}
            {events.length === 1 ? "event" : "events"}
          </span>
        </div>
        {status && <Notice>{status}</Notice>}
        {events.length ? (
          <pre
            className="trace-log"
            tabIndex={0}
            aria-label="Trace output"
            translate="no"
          >
            {events.slice(-200).join("\n")}
          </pre>
        ) : (
          <p className="muted">
            {active
              ? "Waiting for matching traffic."
              : "Start a trace to capture matching traffic."}
          </p>
        )}
        {events.length > 200 && (
          <p className="muted">
            Showing the latest 200 events. Download for the full capture.
          </p>
        )}
      </section>
    </>
  );
}

import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { download, message, post, read, request, RequestError } from "./api";
import type { Session } from "./api";
import { Field, Heading, JSONView, Notice } from "./common";

type ConfigField = {
  key: string;
  kind: string;
  display?: string;
  set?: boolean;
  value?: unknown;
  children?: ConfigField[];
  items?: ConfigField[];
  doc?: { description?: string };
};

function ConfigTree({ fields }: { fields: ConfigField[] }) {
  return (
    <dl className="config-tree">
      {fields.map((field, index) => {
        const children = field.children ?? field.items;
        const label = field.key || `Item ${index + 1}`;
        const value =
          field.display ??
          (field.set !== undefined
            ? field.set
              ? "Set"
              : "Unset"
            : JSON.stringify(field.value ?? null));
        return (
          <div key={index}>
            <dt className="mono" translate="no">
              {label}
            </dt>
            <dd>
              {children?.length ? (
                <details>
                  <summary>Show fields</summary>
                  <ConfigTree fields={children} />
                </details>
              ) : (
                <span className="mono">{value}</span>
              )}
              {field.doc?.description && (
                <p className="muted">{field.doc.description}</p>
              )}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}

export function Settings({ session }: { session: Session }) {
  const [onlyOverrides, setOnlyOverrides] = useState(false);
  const [fields, setFields] = useState<ConfigField[]>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    read<{ fields: ConfigField[] }>(
      `admin/x/v1/config?non_defaults=${onlyOverrides}`,
      session,
      { signal: controller.signal },
    )
      .then((result) => setFields(result.fields ?? []))
      .catch((error) => {
        if (!controller.signal.aborted) setError(message(error));
      });
    return () => controller.abort();
  }, [session, onlyOverrides]);
  return (
    <>
      <Heading title="Configuration" />
      <section className="panel">
        <div className="section-heading">
          <h2>Effective settings</h2>
          <label className="check">
            <input
              type="checkbox"
              checked={onlyOverrides}
              onChange={(event) => {
                setFields(undefined);
                setError("");
                setOnlyOverrides(event.target.checked);
              }}
            />{" "}
            Overrides only
          </label>
        </div>
        {error ? (
          <Notice error>{error}</Notice>
        ) : fields ? (
          fields.length ? (
            <ConfigTree fields={fields} />
          ) : (
            <p>No overrides were reported.</p>
          )
        ) : (
          <Notice>Loading settings…</Notice>
        )}
      </section>
    </>
  );
}

type Snapshot = {
  id: string;
  kind: string;
  created_at: string;
  expires_at: string;
  nodes_known?: string[];
  nodes_responded?: string[];
  partial: boolean;
};
type List = { snapshots?: Snapshot[]; next_cursor?: string };
type Rows = { snapshot: Snapshot; rows?: unknown[]; next_cursor?: string };
const snapshotsPath = "admin/x/v1/snapshots";
function pageQuery(cursor: string) {
  return `?${new URLSearchParams({ limit: "50", ...(cursor ? { cursor } : {}) })}`;
}

export function Snapshots({ session }: { session: Session }) {
  const [kind, setKind] = useState("connections");
  const [list, setList] = useState<List>();
  const [rows, setRows] = useState<Rows>();
  const [rowCursor, setRowCursor] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [unavailable, setUnavailable] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    read<List>(snapshotsPath + pageQuery(""), session, {
      signal: controller.signal,
    })
      .then(setList)
      .catch((error) => {
        if (controller.signal.aborted) return;
        if (error instanceof RequestError && error.status === 404)
          setUnavailable(true);
        else setError(message(error));
      });
    return () => controller.abort();
  }, [session]);

  async function perform(update: () => Promise<void>) {
    setError("");
    setBusy(true);
    try {
      await update();
    } catch (error) {
      setError(message(error));
    } finally {
      setBusy(false);
    }
  }

  async function capture(event: FormEvent) {
    event.preventDefault();
    await perform(async () => {
      const snapshot = await read<Snapshot>(
        snapshotsPath,
        session,
        post({ kind }),
      );
      setList(await read<List>(snapshotsPath + pageQuery(""), session));
      await select(snapshot.id);
    });
  }

  async function select(id: string, cursor = "") {
    const path = `${snapshotsPath}/${encodeURIComponent(id)}/rows`;
    const result = await read<Rows>(path + pageQuery(cursor), session);
    setRows(result);
    setRowCursor(cursor);
  }

  async function exportRows() {
    if (!rows) return;
    const { id } = rows.snapshot;
    const path = `${snapshotsPath}/${encodeURIComponent(id)}/export`;
    const response = await request(path + pageQuery(rowCursor), session);
    download(await response.blob(), `snapshot-${id}.json`);
  }

  return (
    <>
      <Heading title="Snapshots" />
      {error && <Notice error>{error}</Notice>}
      {unavailable && (
        <Notice>Snapshots are unavailable on this instance.</Notice>
      )}
      {!list && !unavailable && !error && <Notice>Loading snapshots…</Notice>}
      {list && (
        <>
          {session.role === "admin" && (
            <form className="panel controls" onSubmit={capture}>
              <Field title="Capture type">
                <select
                  name="kind"
                  value={kind}
                  disabled={busy}
                  onChange={(event) => setKind(event.target.value)}
                >
                  <option value="connections">Connections</option>
                  <option value="channels">Channels</option>
                </select>
              </Field>
              <button className="primary" disabled={busy}>
                Capture snapshot
              </button>
            </form>
          )}
          <section className="panel">
            <h2>Recent snapshots</h2>
            {list.snapshots?.length ? (
              <ul className="snapshot-list">
                {list.snapshots.map((snapshot) => (
                  <li key={snapshot.id}>
                    <button
                      disabled={busy}
                      onClick={() => perform(() => select(snapshot.id))}
                    >
                      <strong>
                        {snapshot.kind === "channels"
                          ? "Channels"
                          : "Connections"}
                      </strong>
                      <time dateTime={snapshot.created_at}>
                        {new Date(snapshot.created_at).toLocaleString()}
                      </time>
                      {snapshot.partial && (
                        <span className="badge">Partial</span>
                      )}
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <p>No snapshots are available.</p>
            )}
            {list.next_cursor && (
              <button
                disabled={busy}
                onClick={() =>
                  perform(async () =>
                    setList(
                      await read<List>(
                        snapshotsPath + pageQuery(list.next_cursor ?? ""),
                        session,
                      ),
                    ),
                  )
                }
              >
                Next capture page
              </button>
            )}
            <button
              disabled={busy}
              onClick={() =>
                perform(async () =>
                  setList(
                    await read<List>(snapshotsPath + pageQuery(""), session),
                  ),
                )
              }
            >
              Latest captures
            </button>
          </section>
          {rows && (
            <section className="panel">
              <div className="section-heading">
                <h2>Capture rows</h2>
                {session.role === "admin" && (
                  <button disabled={busy} onClick={() => perform(exportRows)}>
                    Download page
                  </button>
                )}
              </div>
              <p className="muted">
                {rows.snapshot.nodes_responded?.length ?? 0} of{" "}
                {rows.snapshot.nodes_known?.length ?? 0} nodes responded.
              </p>
              {rows.snapshot.partial && (
                <Notice>
                  Partial capture. Some nodes could not contribute.
                </Notice>
              )}
              <JSONView data={rows.rows ?? []} />
              <div className="actions">
                {rowCursor && (
                  <button
                    disabled={busy}
                    onClick={() => perform(() => select(rows.snapshot.id))}
                  >
                    First row page
                  </button>
                )}
                {rows.next_cursor && (
                  <button
                    disabled={busy}
                    onClick={() =>
                      perform(() => select(rows.snapshot.id, rows.next_cursor))
                    }
                  >
                    Next row page
                  </button>
                )}
              </div>
            </section>
          )}
        </>
      )}
    </>
  );
}
